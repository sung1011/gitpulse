package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/config"
	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
	"github.com/sung1011/gitpulse/internal/tui"
	"github.com/sung1011/gitpulse/internal/worker"
)

var version = "dev"

func main() {
	var (
		repoFlag        = flag.String("repo", ".", "Path to primary Git repository")
		limitFlag       = flag.Int("limit", 0, "Number of recent commits to display (default 20)")
		outputFlag      = flag.String("output", "", "Local file path (.md or .json) to persist summaries")
		configFlag      = flag.String("config", "", "Path to optional YAML config file")
		modelFlag       = flag.String("model", "", "Override AI model name (e.g. gemini-2.5-flash)")
		firstParentFlag = flag.Bool("first-parent", false, "Follow only the first parent commit on merges")
		chronological   = flag.Bool("asc", false, "Sort commits oldest-first in --no-tui mode")
		noTUI           = flag.Bool("no-tui", false, "Run once, print summaries to stdout, and exit")
		catchUpFlag     = flag.Bool("catchup", false, "Generate a cross-repo Catch-Up briefing since last view (or last 24h) and exit")
		mockAI          = flag.Bool("mock-ai", false, "Use offline mock AI summarizer (for testing/demo)")
		versionFlag     = flag.Bool("version", false, "Print version and exit")
	)
	flag.StringVar(outputFlag, "o", "", "Alias for --output")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("gitpulse %s\n", version)
		return
	}

	repoFlagExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "repo" {
			repoFlagExplicit = true
		}
	})

	cfg, err := config.Load(*configFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gitpulse: load config: %v\n", err)
		os.Exit(1)
	}
	if *limitFlag > 0 {
		cfg.Limit = *limitFlag
	}
	if *outputFlag != "" {
		cfg.OutputFile = *outputFlag
	}
	if *modelFlag != "" {
		cfg.Model = *modelFlag
	}

	primaryPath := *repoFlag
	primaryName := ""
	var secondaryRepos []config.RepoConfig
	if !repoFlagExplicit && len(cfg.Repos) > 0 {
		primaryPath = cfg.Repos[0].Path
		primaryName = cfg.Repos[0].Name
		secondaryRepos = cfg.Repos[1:]
	} else if len(cfg.Repos) > 0 {
		secondaryRepos = cfg.Repos
	}

	absPrimary, err := filepath.Abs(config.ExpandPath(primaryPath))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gitpulse: resolve path: %v\n", err)
		os.Exit(1)
	}
	primaryRoot, err := git.ResolveRepoRoot(absPrimary)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gitpulse: %v\n", err)
		os.Exit(1)
	}
	if primaryName == "" {
		primaryName = filepath.Base(primaryRoot)
	}

	st, err := store.Open(cfg.StorePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gitpulse: open json store (%s): %v\n", cfg.StorePath, err)
		os.Exit(1)
	}
	defer st.Close()

	prevLastViewed := st.LastViewedAt()

	var summarizer ai.Summarizer
	if *mockAI {
		summarizer = &ai.MockClient{Delay: 50 * time.Millisecond}
	} else {
		summarizer = ai.NewOpenAIClient(cfg.BaseURL, cfg.APIKey, cfg.Model)
	}

	// Resolve all valid repos (primary + secondary).
	type resolvedRepo struct {
		name      string
		root      string
		isPrimary bool
	}
	seenRoots := map[string]bool{primaryRoot: true}
	resolved := []resolvedRepo{{name: primaryName, root: primaryRoot, isPrimary: true}}
	for _, wr := range secondaryRepos {
		absPath, err := filepath.Abs(config.ExpandPath(wr.Path))
		if err != nil {
			fmt.Fprintf(os.Stderr, "gitpulse: warning: skip repo %q: %v\n", wr.Path, err)
			continue
		}
		root, err := git.ResolveRepoRoot(absPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gitpulse: warning: skip repo %q: %v\n", wr.Path, err)
			continue
		}
		if seenRoots[root] {
			continue
		}
		seenRoots[root] = true
		name := strings.TrimSpace(wr.Name)
		if name == "" {
			name = filepath.Base(root)
		}
		resolved = append(resolved, resolvedRepo{name: name, root: root, isPrimary: false})
	}

	if *catchUpFlag {
		var repoInputs []catchUpRepoInput
		for _, rr := range resolved {
			repoInputs = append(repoInputs, catchUpRepoInput{name: rr.name, root: rr.root})
		}
		if err := runCatchUpCLI(repoInputs, prevLastViewed, cfg, *firstParentFlag, st, summarizer); err != nil {
			fmt.Fprintf(os.Stderr, "gitpulse: %v\n", err)
			os.Exit(1)
		}
		_ = st.SetLastViewedAt(time.Now())
		return
	}

	pool := worker.NewPool(worker.Options{
		RepoRoot:        primaryRoot,
		Concurrency:     cfg.Concurrency,
		MaxDiffChars:    cfg.MaxDiffChars,
		RequestInterval: time.Duration(cfg.RequestInterval()) * time.Millisecond,
		Excludes:        cfg.ExcludePatterns,
		Language:        cfg.Language,
		Summarizer:      summarizer,
		Store:           st,
	})
	defer pool.Close()

	if *noTUI {
		if err := runOneShot(primaryRoot, cfg, *firstParentFlag, *chronological, st, pool); err != nil {
			fmt.Fprintf(os.Stderr, "gitpulse: %v\n", err)
			os.Exit(1)
		}
		_ = st.SetLastViewedAt(time.Now())
		return
	}

	// Build watchers for all resolved repos.
	var watchers []*git.Watcher
	defer func() {
		for _, w := range watchers {
			_ = w.Close()
		}
	}()

	var targets []tui.RepoTarget
	var primaryWatcher *git.Watcher
	for _, rr := range resolved {
		gitDir, err := git.ResolveGitDir(rr.root)
		if err != nil {
			if rr.isPrimary {
				fmt.Fprintf(os.Stderr, "gitpulse: %v\n", err)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "gitpulse: warning: skip repo %q: %v\n", rr.root, err)
			continue
		}
		w, err := git.NewWatcher(gitDir, 300*time.Millisecond)
		if err != nil {
			if rr.isPrimary {
				fmt.Fprintf(os.Stderr, "gitpulse: start watcher: %v\n", err)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "gitpulse: warning: watcher failed for %q: %v\n", rr.root, err)
			continue
		}
		watchers = append(watchers, w)
		if rr.isPrimary {
			primaryWatcher = w
		}
		targets = append(targets, tui.RepoTarget{
			Name:      rr.name,
			Root:      rr.root,
			IsPrimary: rr.isPrimary,
			Watcher:   w,
		})
	}

	model := tui.NewModel(tui.Options{
		RepoRoot:            primaryRoot,
		Watcher:             primaryWatcher,
		Repos:               targets,
		BackgroundSummarize: cfg.ShouldBackgroundSummarize(),
		FetchInterval:       time.Duration(cfg.FetchInterval()) * time.Second,
		PrevLastViewed:      prevLastViewed,
		Language:            cfg.Language,
		Limit:               cfg.Limit,
		FirstParent:         *firstParentFlag,
		ModelName:           summarizer.ModelName(),
		OutputFile:          cfg.OutputFile,
		Summarizer:          summarizer,
		Store:               st,
		Pool:                pool,
	})

	prog := tea.NewProgram(model, tea.WithAltScreen())

	// Gracefully quit TUI on SIGTERM/SIGHUP (e.g. closing terminal tab) so last_viewed_at is persisted.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGHUP)
	doneSig := make(chan struct{})
	go func() {
		select {
		case <-sigCh:
			prog.Quit()
		case <-doneSig:
		}
	}()

	_, runErr := prog.Run()
	signal.Stop(sigCh)
	close(doneSig)

	// Persist last viewed timestamp on exit so next launch auto-catches up on newer commits.
	_ = st.SetLastViewedAt(time.Now())

	if runErr != nil {
		fmt.Fprintf(os.Stderr, "gitpulse: TUI error: %v\n", runErr)
		os.Exit(1)
	}
}

type catchUpRepoInput struct {
	name string
	root string
}

func runCatchUpCLI(
	repos []catchUpRepoInput,
	prevLastViewed time.Time,
	cfg config.Config,
	firstParent bool,
	st *store.Store,
	summarizer ai.Summarizer,
) error {
	collectSince := func(since time.Time) []ai.CatchUpCommit {
		var out []ai.CatchUpCommit
		for _, rr := range repos {
			commits, err := git.RecentCommits(rr.root, cfg.Limit, firstParent)
			if err != nil {
				continue
			}
			hashes := make([]string, len(commits))
			for i, c := range commits {
				hashes[i] = c.Hash
			}
			cached, _ := st.GetMany(rr.root, hashes)
			for _, c := range commits {
				if !c.Date.After(since) {
					continue
				}
				entry := ai.CatchUpCommit{
					RepoName:  rr.name,
					ShortHash: c.ShortHash,
					Author:    c.Author,
					Date:      c.Date,
					Subject:   c.Subject,
				}
				if rec, ok := cached[c.Hash]; ok {
					entry.ChangeType = rec.ChangeType
					entry.RiskLevel = rec.RiskLevel
					entry.RiskReason = rec.RiskReason
					entry.Brief = rec.Brief
				}
				out = append(out, entry)
			}
		}
		slices.SortFunc(out, func(a, b ai.CatchUpCommit) int {
			if a.Date.After(b.Date) {
				return -1
			}
			if a.Date.Before(b.Date) {
				return 1
			}
			return 0
		})
		return out
	}

	since := prevLastViewed
	var commits []ai.CatchUpCommit
	if !since.IsZero() {
		commits = collectSince(since)
	}
	if len(commits) == 0 {
		since = time.Now().Add(-24 * time.Hour)
		commits = collectSince(since)
	}
	if len(commits) == 0 {
		fmt.Println("上次查看后及最近 24 小时内所有监控仓库均无新提交。")
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	briefing, err := summarizer.SummarizeCatchUp(ctx, ai.CatchUpRequest{
		Since:    since,
		Commits:  commits,
		Language: cfg.Language,
	})
	if err != nil {
		return fmt.Errorf("catchup summarize: %w", err)
	}

	header := fmt.Sprintf("# GitPulse Catch-Up 简报（自 %s 起，共 %d 条新提交）\n\n",
		since.Format("2006-01-02 15:04"), len(commits))
	full := header + briefing + "\n"
	fmt.Print(full)

	if cfg.OutputFile != "" {
		if err := os.WriteFile(cfg.OutputFile, []byte(full), 0o644); err != nil {
			return fmt.Errorf("write catchup output: %w", err)
		}
		fmt.Printf("\nSaved to %s\n", cfg.OutputFile)
	}
	return nil
}

func runOneShot(
	repoRoot string,
	cfg config.Config,
	firstParent bool,
	asc bool,
	st *store.Store,
	pool *worker.Pool,
) error {
	branch := git.CurrentBranch(repoRoot)
	commits, err := git.RecentCommits(repoRoot, cfg.Limit, firstParent)
	if err != nil {
		return err
	}
	if asc {
		slices.Reverse(commits)
	}

	hashes := make([]string, len(commits))
	for i, c := range commits {
		hashes[i] = c.Hash
	}

	_ = st.PruneRepo(repoRoot, hashes)

	records, err := st.GetMany(repoRoot, hashes)
	if err != nil {
		return err
	}

	pending := 0
	for _, c := range commits {
		if _, ok := records[c.Hash]; ok {
			continue
		}
		if pool.SubmitForRepo(repoRoot, c) {
			pending++
		}
	}

	var errs []string
	for pending > 0 {
		res := <-pool.Results()
		pending--
		if res.Err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", res.CommitHash[:min(7, len(res.CommitHash))], res.Err))
			continue
		}
		records[res.CommitHash] = res.Record
	}

	fmt.Printf("GitPulse · %s (%s) — %d commits\n\n", filepath.Base(repoRoot), branch, len(commits))
	for _, c := range commits {
		summary := c.Subject
		tag := "[----]"
		if rec, ok := records[c.Hash]; ok && rec.Brief != "" {
			summary = rec.Brief
			cType := rec.ChangeType
			if cType == "" {
				cType = "chore"
			}
			tag = fmt.Sprintf("[%-8s]", cType)
			if rec.RiskLevel == "high" {
				tag += " ⚠HIGH"
			} else if rec.RiskLevel == "medium" {
				tag += " !MED"
			}
		}
		fmt.Printf("%s  %s  %-12s  %-16s  %s\n",
			c.Date.Format("2006-01-02 15:04"),
			c.ShortHash,
			c.Author,
			tag,
			summary,
		)
	}

	if cfg.OutputFile != "" {
		if err := store.ExportCommits(cfg.OutputFile, repoRoot, branch, commits, records); err != nil {
			return fmt.Errorf("export %s: %w", cfg.OutputFile, err)
		}
		fmt.Printf("\nSaved to %s\n", cfg.OutputFile)
	}

	if len(errs) > 0 {
		fmt.Fprintf(os.Stderr, "\nWarnings (%d failed):\n- %s\n", len(errs), strings.Join(errs, "\n- "))
	}
	return nil
}
