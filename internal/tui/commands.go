package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
	"github.com/sung1011/gitpulse/internal/worker"
)

type gitChangedMsg struct {
	repoIdx int
}

type repoLoadedMsg struct {
	repoIdx   int
	branch    string
	commits   []git.Commit
	cached    map[string]store.Record
	err       error
	showToast bool
}

type lastViewedSavedMsg struct{}
type remoteTickMsg struct{}

type remoteStatusMsg struct {
	repoIdx int
	status  git.RemoteStatus
	err     error
	manual  bool
}

type gitPullResultMsg struct {
	repoIdx int
	output  string
	err     error
}

type catchUpResultMsg struct {
	content string
	err     error
}

type catchUpReadyTimeoutMsg struct{}
type workerResultMsg worker.Result

type fullDiffLoadedMsg struct {
	repoRoot string
	hash     string
	diff     git.CommitDiff
	err      error
}

type askCommitResultMsg struct {
	reqID    int
	repoRoot string
	hash     string
	question string
	answer   string
	model    string
	err      error
}

func (m Model) loadRepoCmd(repoIdx int, showToast bool) tea.Cmd {
	if repoIdx < 0 || repoIdx >= len(m.repos) {
		return nil
	}
	repoRoot := m.repos[repoIdx].Root
	limit := m.opts.Limit
	firstParent := m.firstParent
	st := m.opts.Store

	return func() tea.Msg {
		branch := git.CurrentBranch(repoRoot)
		commits, err := git.RecentCommits(repoRoot, limit, firstParent)
		if err != nil {
			return repoLoadedMsg{repoIdx: repoIdx, branch: branch, err: err, showToast: showToast}
		}

		hashes := make([]string, len(commits))
		for i, c := range commits {
			hashes[i] = c.Hash
		}

		var cached map[string]store.Record
		if st != nil {
			_ = st.PruneRepo(repoRoot, hashes)
			if got, err := st.GetMany(repoRoot, hashes); err == nil {
				cached = got
			}
		}

		return repoLoadedMsg{
			repoIdx:   repoIdx,
			branch:    branch,
			commits:   commits,
			cached:    cached,
			showToast: showToast,
		}
	}
}

func saveLastViewedCmd(st *store.Store, t time.Time) tea.Cmd {
	if st == nil {
		return nil
	}
	return func() tea.Msg {
		_ = st.SetLastViewedAt(t)
		return lastViewedSavedMsg{}
	}
}

func scheduleRemoteTick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg {
		return remoteTickMsg{}
	})
}

func fetchRemoteCmd(repoIdx int, repoRoot string, manual bool) tea.Cmd {
	return func() tea.Msg {
		status, err := git.FetchAndCheckRemote(repoRoot)
		return remoteStatusMsg{repoIdx: repoIdx, status: status, err: err, manual: manual}
	}
}

func pullRepoCmd(repoIdx int, repoRoot string) tea.Cmd {
	return func() tea.Msg {
		out, err := git.Pull(repoRoot)
		return gitPullResultMsg{repoIdx: repoIdx, output: out, err: err}
	}
}

func generateCatchUpCmd(sum ai.Summarizer, req ai.CatchUpRequest) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		content, err := sum.SummarizeCatchUp(ctx, req)
		return catchUpResultMsg{content: content, err: err}
	}
}

func catchUpWaitTimeoutCmd(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg {
		return catchUpReadyTimeoutMsg{}
	})
}

func waitForGitChange(repoIdx int, w *git.Watcher) tea.Cmd {
	return func() tea.Msg {
		if w == nil {
			return nil
		}
		_, ok := <-w.Events()
		if !ok {
			return nil
		}
		return gitChangedMsg{repoIdx: repoIdx}
	}
}

func waitForWorker(p *worker.Pool) tea.Cmd {
	return func() tea.Msg {
		if p == nil {
			return nil
		}
		res, ok := <-p.Results()
		if !ok {
			return nil
		}
		return workerResultMsg(res)
	}
}

func loadFullDiffCmd(repoRoot, hash string) tea.Cmd {
	return func() tea.Msg {
		diff, err := git.GetFullCommitDiff(repoRoot, hash, 200000)
		return fullDiffLoadedMsg{repoRoot: repoRoot, hash: hash, diff: diff, err: err}
	}
}

func askCommitCmd(reqID int, repoRoot string, sum ai.Summarizer, req ai.AskCommitRequest) tea.Cmd {
	return func() tea.Msg {
		// If the user submits a question before the full diff finishes loading, fetch it on demand.
		if req.Diff.Diff == "" && req.Diff.Stat == "" && repoRoot != "" && req.Commit.Hash != "" {
			if diff, err := git.GetFullCommitDiff(repoRoot, req.Commit.Hash, 32000); err == nil {
				req.Diff = diff
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		answer, err := sum.AskCommit(ctx, req)
		return askCommitResultMsg{
			reqID:    reqID,
			repoRoot: repoRoot,
			hash:     req.Commit.Hash,
			question: req.Question,
			answer:   answer,
			model:    sum.ModelName(),
			err:      err,
		}
	}
}
