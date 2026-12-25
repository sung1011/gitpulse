package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/config"
	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
	"github.com/sung1011/gitpulse/internal/tui"
	"github.com/sung1011/gitpulse/internal/worker"
)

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
		mockAI          = flag.Bool("mock-ai", false, "Use offline mock AI summarizer (for testing/demo)")
	)
	flag.StringVar(outputFlag, "o", "", "Alias for --output")
	flag.Parse()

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

	var summarizer ai.Summarizer
	if *mockAI {
		summarizer = &ai.MockClient{Delay: 50 * time.Millisecond}
	} else {
		summarizer = ai.NewOpenAIClient(cfg.BaseURL, cfg.APIKey, cfg.Model)
	}

	pool := worker.NewPool(worker.Options{
		RepoRoot:     primaryRoot,
		Concurrency:  cfg.Concurrency,
		MaxDiffChars: cfg.MaxDiffChars,
		Excludes:     cfg.ExcludePatterns,
		Language:     cfg.Language,
		Summarizer:   summarizer,
		Store:        st,
	})
	defer pool.Close()

	if *noTUI {
		if err := runOneShot(primaryRoot, cfg, *firstParentFlag, *chronological, st, pool); err != nil {
			fmt.Fprintf(os.Stderr, "gitpulse: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Build monitored repo targets (first repo is primary, remaining are secondary).
	seenRoots := map[string]bool{primaryRoot: true}
	var watchers []*git.Watcher
	defer func() {
		for _, w := range watchers {
			_ = w.Close()
		}
	}()

	primaryGitDir, err := git.ResolveGitDir(primaryRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gitpulse: %v\n", err)
		os.Exit(1)
	}
	primaryWatcher, err := git.NewWatcher(primaryGitDir, 300*time.Millisecond)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gitpulse: start watcher: %v\n", err)
		os.Exit(1)
	}
	watchers = append(watchers, primaryWatcher)

	targets := []tui.RepoTarget{
		{
			Name:      primaryName,
			Root:      primaryRoot,
			IsPrimary: true,
			Watcher:   primaryWatcher,
		},
	}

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

		gitDir, err := git.ResolveGitDir(root)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gitpulse: warning: skip repo %q: %v\n", wr.Path, err)
			continue
		}
		w, err := git.NewWatcher(gitDir, 300*time.Millisecond)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gitpulse: warning: watcher failed for %q: %v\n", wr.Path, err)
			continue
		}
		watchers = append(watchers, w)

		name := strings.TrimSpace(wr.Name)
		if name == "" {
			name = filepath.Base(root)
		}
		targets = append(targets, tui.RepoTarget{
			Name:      name,
			Root:      root,
			IsPrimary: false,
			Watcher:   w,
		})
	}

	model := tui.NewModel(tui.Options{
		RepoRoot:            primaryRoot,
		Watcher:             primaryWatcher,
		Repos:               targets,
		BackgroundSummarize: cfg.ShouldBackgroundSummarize(),
		FetchInterval:       time.Duration(cfg.FetchInterval()) * time.Second,
		Limit:               cfg.Limit,
		FirstParent:         *firstParentFlag,
		ModelName:           summarizer.ModelName(),
		OutputFile:          cfg.OutputFile,
		Store:               st,
		Pool:                pool,
	})

	prog := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := prog.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "gitpulse: TUI error: %v\n", err)
		os.Exit(1)
	}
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
