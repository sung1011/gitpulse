package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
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
type fullDiffLoadedMsg struct {
	hash string
	diff git.CommitDiff
	err  error
}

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

	// Search / filter state.
	searching   bool
	searchInput textinput.Model
	filterQuery string

	// Fullscreen detail & colored diff viewport state.
	detailMode     bool
	detailCommit   git.Commit
	detailLoading  bool
	detailDiff     git.CommitDiff
	detailErr      string
	detailViewport viewport.Model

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

	ti := textinput.New()
	ti.Placeholder = "输入关键词或作者名（支持空格多条件，Enter 确认，Esc 清除）"
	ti.Prompt = "/ "
	ti.CharLimit = 128

	vp := viewport.New(96, 24)

	return Model{
		opts:           opts,
		branch:         git.CurrentBranch(opts.RepoRoot),
		records:        make(map[string]store.Record),
		pending:        make(map[string]bool),
		errors:         make(map[string]string),
		firstParent:    opts.FirstParent,
		searchInput:    ti,
		detailViewport: vp,
		spinner:        sp,
		width:          100,
		height:         30,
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

func loadFullDiffCmd(repoRoot, hash string) tea.Cmd {
	return func() tea.Msg {
		diff, err := git.GetFullCommitDiff(repoRoot, hash, 200000)
		return fullDiffLoadedMsg{hash: hash, diff: diff, err: err}
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeDetailViewport()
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
		if m.detailMode && m.detailCommit.Hash == msg.CommitHash {
			m.refreshDetailViewportContent()
		}
		return m, waitForWorker(m.opts.Pool)

	case fullDiffLoadedMsg:
		if m.detailMode && m.detailCommit.Hash == msg.hash {
			m.detailLoading = false
			if msg.err != nil {
				m.detailErr = msg.err.Error()
			} else {
				m.detailDiff = msg.diff
				m.detailErr = ""
			}
			m.refreshDetailViewportContent()
			m.detailViewport.GotoTop()
		}
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.detailMode {
			return m.updateDetailKey(msg)
		}
		if m.searching {
			return m.updateSearchKey(msg)
		}
		return m.updateListKey(msg)
	}

	if m.detailMode {
		var cmd tea.Cmd
		m.detailViewport, cmd = m.detailViewport.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m Model) updateSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.searching = false
		m.filterQuery = ""
		m.searchInput.SetValue("")
		m.searchInput.Blur()
		m.clampCursor()
		m.statusMsg = "已清除过滤条件"
		m.statusErr = false
		return m, nil
	case "enter":
		m.searching = false
		m.searchInput.Blur()
		m.clampCursor()
		return m, nil
	}

	var cmd tea.Cmd
	m.searchInput, cmd = m.searchInput.Update(msg)
	m.filterQuery = strings.TrimSpace(m.searchInput.Value())
	m.clampCursor()
	return m, cmd
}

func (m Model) updateDetailKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "enter", "backspace":
		m.detailMode = false
		return m, nil
	case "y":
		m.copyCommit(m.detailCommit)
		return m, nil
	case "r":
		m.regenerateCommit(m.detailCommit)
		m.refreshDetailViewportContent()
		return m, nil
	case "g":
		m.detailViewport.GotoTop()
		return m, nil
	case "G":
		m.detailViewport.GotoBottom()
		return m, nil
	}

	var cmd tea.Cmd
	m.detailViewport, cmd = m.detailViewport.Update(msg)
	return m, cmd
}

func (m Model) updateListKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	visible := m.visibleCommits()

	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "esc":
		if m.filterQuery != "" {
			m.filterQuery = ""
			m.searchInput.SetValue("")
			m.clampCursor()
			m.statusMsg = "已清除过滤条件"
			m.statusErr = false
		}
	case "/":
		m.searching = true
		m.searchInput.Focus()
		return m, textinput.Blink
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(visible)-1 {
			m.cursor++
		}
	case "g":
		m.cursor = 0
	case "G":
		if len(visible) > 0 {
			m.cursor = len(visible) - 1
		}
	case "enter":
		if c, ok := m.selectedCommit(); ok {
			m.detailMode = true
			m.detailCommit = c
			m.detailLoading = true
			m.detailDiff = git.CommitDiff{}
			m.detailErr = ""
			m.resizeDetailViewport()
			m.refreshDetailViewportContent()
			m.detailViewport.GotoTop()
			return m, loadFullDiffCmd(m.opts.RepoRoot, c.Hash)
		}
	case "y":
		if c, ok := m.selectedCommit(); ok {
			m.copyCommit(c)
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
	case "u":
		step := max(1, (m.height-14)/2)
		m.cursor = max(0, m.cursor-step)
	case "d":
		step := max(1, (m.height-14)/2)
		if len(visible) > 0 {
			m.cursor = min(len(visible)-1, m.cursor+step)
		}
	case "r":
		if c, ok := m.selectedCommit(); ok {
			m.regenerateCommit(c)
		}
	case "R":
		m.regenerateAll()
	case "e":
		m.manualExport()
	}

	return m, nil
}

func (m Model) visibleCommits() []git.Commit {
	query := strings.TrimSpace(m.filterQuery)
	if query == "" {
		return m.commits
	}
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return m.commits
	}

	out := make([]git.Commit, 0, len(m.commits))
	for _, c := range m.commits {
		if m.matchesFilter(c, tokens) {
			out = append(out, c)
		}
	}
	return out
}

func (m Model) matchesFilter(c git.Commit, tokens []string) bool {
	var b strings.Builder
	b.WriteString(c.ShortHash)
	b.WriteByte(' ')
	b.WriteString(c.Author)
	b.WriteByte(' ')
	b.WriteString(c.RawMessage())
	if rec, ok := m.records[c.Hash]; ok {
		b.WriteByte(' ')
		b.WriteString(rec.ChangeType)
		b.WriteByte(' ')
		b.WriteString(rec.RiskLevel)
		b.WriteByte(' ')
		b.WriteString(rec.RiskReason)
		b.WriteByte(' ')
		b.WriteString(rec.Brief)
		for _, d := range rec.Details {
			b.WriteByte(' ')
			b.WriteString(d)
		}
	}
	haystack := strings.ToLower(b.String())
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func (m Model) selectedCommit() (git.Commit, bool) {
	visible := m.visibleCommits()
	if len(visible) == 0 || m.cursor < 0 || m.cursor >= len(visible) {
		return git.Commit{}, false
	}
	return visible[m.cursor], true
}

func (m *Model) clampCursor() {
	visible := m.visibleCommits()
	if len(visible) == 0 {
		m.cursor = 0
		return
	}
	if m.cursor >= len(visible) {
		m.cursor = len(visible) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m *Model) resizeDetailViewport() {
	vpW := m.width
	if vpW < 60 {
		vpW = 60
	}
	vpH := m.height - 4
	if vpH < 10 {
		vpH = 10
	}
	m.detailViewport.Width = vpW
	m.detailViewport.Height = vpH
	if m.detailMode {
		m.refreshDetailViewportContent()
	}
}

func (m *Model) refreshDetailViewportContent() {
	m.detailViewport.SetContent(m.buildFullDetailContent())
}

func (m *Model) copyCommit(c git.Commit) {
	rec, hasRec := m.records[c.Hash]
	text := formatCopyText(c, rec, hasRec)
	if err := copyToClipboard(text); err != nil {
		m.statusMsg = fmt.Sprintf("复制失败: %v", err)
		m.statusErr = true
		return
	}
	m.statusMsg = fmt.Sprintf("已复制 %s 摘要到剪贴板", c.ShortHash)
	m.statusErr = false
}

func formatCopyText(c git.Commit, rec store.Record, hasRec bool) string {
	if !hasRec || strings.TrimSpace(rec.Brief) == "" {
		return fmt.Sprintf("%s %s", c.ShortHash, c.Subject)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", c.ShortHash, rec.Brief)
	for _, d := range rec.Details {
		fmt.Fprintf(&b, "\n- %s", d)
	}
	return b.String()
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
	m.clampCursor()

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

func (m *Model) regenerateCommit(c git.Commit) {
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

func (m *Model) regenerateAll() {
	targets := m.visibleCommits()
	if len(targets) == 0 {
		return
	}
	queued := 0
	for _, c := range targets {
		delete(m.records, c.Hash)
		delete(m.errors, c.Hash)
		if m.opts.Store != nil {
			_ = m.opts.Store.Delete(m.opts.RepoRoot, c.Hash)
		}
		if m.opts.Pool != nil && m.opts.Pool.Submit(c) {
			m.pending[c.Hash] = true
			queued++
		}
	}
	if queued > 0 {
		m.statusMsg = fmt.Sprintf("正在重新总结全部 %d 条 commit…", queued)
	} else {
		m.statusMsg = fmt.Sprintf("已清空 %d 条缓存摘要", len(targets))
	}
	m.statusErr = false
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
