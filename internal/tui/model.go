package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
	"github.com/sung1011/gitpulse/internal/worker"
)

// Options holds dependencies and initial settings for the TUI.
type Options struct {
	RepoRoot    string
	Limit       int
	FirstParent bool
	ModelName   string
	OutputFile  string
	Store       *store.Store
	Pool        *worker.Pool
	Watcher     *git.Watcher
}

type gitChangedMsg struct{}
type workerResultMsg worker.Result

// Model is the Bubble Tea state machine for gitpulse.
type Model struct {
	opts Options

	branch        string
	commits       []git.Commit
	records       map[string]store.Record
	pending       map[string]bool
	errors        map[string]string
	cursor        int
	chronological bool // false = newest first (default), true = oldest first
	firstParent   bool

	width     int
	height    int
	spinner   spinner.Model
	statusMsg string
	statusErr bool
	lastSync  time.Time
}

// NewModel creates an initialized TUI model.
func NewModel(opts Options) Model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = pendingIconStyle

	return Model{
		opts:        opts,
		branch:      git.CurrentBranch(opts.RepoRoot),
		records:     make(map[string]store.Record),
		pending:     make(map[string]bool),
		errors:      make(map[string]string),
		firstParent: opts.FirstParent,
		spinner:     sp,
		width:       100,
		height:      30,
	}
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.spinner.Tick,
		func() tea.Msg { return gitChangedMsg{} },
		waitForWorker(m.opts.Pool),
	}
	if m.opts.Watcher != nil {
		cmds = append(cmds, waitForGitChange(m.opts.Watcher))
	}
	return tea.Batch(cmds...)
}

func waitForGitChange(w *git.Watcher) tea.Cmd {
	return func() tea.Msg {
		if w == nil {
			return nil
		}
		_, ok := <-w.Events()
		if !ok {
			return nil
		}
		return gitChangedMsg{}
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

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case gitChangedMsg:
		m.reloadCommits()
		if m.opts.Watcher != nil {
			return m, waitForGitChange(m.opts.Watcher)
		}
		return m, nil

	case workerResultMsg:
		delete(m.pending, msg.CommitHash)
		if msg.Err != nil {
			m.errors[msg.CommitHash] = msg.Err.Error()
			m.statusMsg = fmt.Sprintf("总结失败 (%s): %v", shortHash(msg.CommitHash), msg.Err)
			m.statusErr = true
		} else {
			delete(m.errors, msg.CommitHash)
			m.records[msg.CommitHash] = msg.Record
			m.statusMsg = fmt.Sprintf("已更新摘要 %s", msg.Record.ShortHash)
			m.statusErr = false
			m.autoExportIfConfigured()
		}
		return m, waitForWorker(m.opts.Pool)

	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.commits)-1 {
				m.cursor++
			}
		case "g":
			m.cursor = 0
		case "G":
			if len(m.commits) > 0 {
				m.cursor = len(m.commits) - 1
			}
		case "s":
			m.chronological = !m.chronological
			m.applySort()
			if m.chronological {
				m.statusMsg = "排序：时间正序（最早在前）"
			} else {
				m.statusMsg = "排序：时间倒序（最新在前）"
			}
			m.statusErr = false
			m.autoExportIfConfigured()
		case "f":
			m.firstParent = !m.firstParent
			m.reloadCommits()
			if m.firstParent {
				m.statusMsg = "视图：仅主干 (--first-parent)"
			} else {
				m.statusMsg = "视图：全部提交"
			}
			m.statusErr = false
		case "r":
			m.regenerateSelected()
		case "e":
			m.manualExport()
		}
	}

	return m, nil
}

func (m *Model) reloadCommits() {
	m.branch = git.CurrentBranch(m.opts.RepoRoot)
	commits, err := git.RecentCommits(m.opts.RepoRoot, m.opts.Limit, m.firstParent)
	if err != nil {
		m.statusMsg = fmt.Sprintf("读取 Git 失败: %v", err)
		m.statusErr = true
		return
	}

	m.commits = commits
	m.applySort()
	if m.cursor >= len(m.commits) {
		m.cursor = max(0, len(m.commits)-1)
	}

	hashes := make([]string, len(m.commits))
	for i, c := range m.commits {
		hashes[i] = c.Hash
	}

	if m.opts.Store != nil {
		cached, err := m.opts.Store.GetMany(m.opts.RepoRoot, hashes)
		if err == nil {
			for h, rec := range cached {
				m.records[h] = rec
			}
		}
	}

	queued := 0
	for _, c := range m.commits {
		if _, ok := m.records[c.Hash]; ok {
			continue
		}
		if m.opts.Pool != nil && m.opts.Pool.Submit(c) {
			m.pending[c.Hash] = true
			queued++
		}
	}

	m.lastSync = time.Now()
	if queued > 0 {
		m.statusMsg = fmt.Sprintf("检测到 %d 条待总结 commit，正在后台生成…", queued)
		m.statusErr = false
	} else if len(m.commits) == 0 {
		m.statusMsg = "当前仓库还没有任何 commit"
		m.statusErr = false
	} else {
		m.statusMsg = fmt.Sprintf("已加载最近 %d 条 commit（%s）", len(m.commits), m.lastSync.Format("15:04:05"))
		m.statusErr = false
	}

	m.autoExportIfConfigured()
}

func (m *Model) applySort() {
	slices.SortFunc(m.commits, func(a, b git.Commit) int {
		if m.chronological {
			if a.Date.Before(b.Date) {
				return -1
			}
			if a.Date.After(b.Date) {
				return 1
			}
			return 0
		}
		if a.Date.After(b.Date) {
			return -1
		}
		if a.Date.Before(b.Date) {
			return 1
		}
		return 0
	})
}

func (m *Model) regenerateSelected() {
	if len(m.commits) == 0 || m.cursor < 0 || m.cursor >= len(m.commits) {
		return
	}
	c := m.commits[m.cursor]
	delete(m.records, c.Hash)
	delete(m.errors, c.Hash)
	if m.opts.Store != nil {
		_ = m.opts.Store.Delete(m.opts.RepoRoot, c.Hash)
	}
	if m.opts.Pool != nil && m.opts.Pool.Submit(c) {
		m.pending[c.Hash] = true
		m.statusMsg = fmt.Sprintf("正在重新总结 %s…", c.ShortHash)
		m.statusErr = false
	}
}

func (m *Model) autoExportIfConfigured() {
	if m.opts.OutputFile == "" || len(m.commits) == 0 {
		return
	}
	_ = store.ExportCommits(m.opts.OutputFile, m.opts.RepoRoot, m.branch, m.commits, m.records)
}

func (m *Model) manualExport() {
	target := m.opts.OutputFile
	if target == "" {
		target = filepath.Join(m.opts.RepoRoot, "gitpulse-summary.md")
	}
	if err := store.ExportCommits(target, m.opts.RepoRoot, m.branch, m.commits, m.records); err != nil {
		m.statusMsg = fmt.Sprintf("导出失败: %v", err)
		m.statusErr = true
		return
	}
	m.statusMsg = fmt.Sprintf("已持久化导出到 %s", target)
	m.statusErr = false
}

func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}

// Compile-time check that lipgloss is used via styles.go.
var _ = lipgloss.Left
