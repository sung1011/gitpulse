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

// RepoTarget describes a single repository monitored by the TUI.
type RepoTarget struct {
	Name      string
	Root      string
	IsPrimary bool
	Watcher   *git.Watcher
}

// Options holds dependencies and initial settings for the TUI.
type Options struct {
	RepoRoot            string
	Watcher             *git.Watcher
	Repos               []RepoTarget
	BackgroundSummarize bool
	FetchInterval       time.Duration
	Limit               int
	FirstParent         bool
	ModelName           string
	OutputFile          string
	Store               *store.Store
	Pool                *worker.Pool
}

type repoState struct {
	Name           string
	Root           string
	IsPrimary      bool
	Branch         string
	Commits        []git.Commit
	Records        map[string]store.Record
	Pending        map[string]bool
	Errors         map[string]string
	Watcher        *git.Watcher
	SeenHashes     map[string]bool
	Initialized    bool
	UnreadCount    int
	UnreadHighRisk bool
	LastUpdated    time.Time
	Remote         git.RemoteStatus
	Fetching       bool
	Pulling        bool
}

type gitChangedMsg struct {
	repoIdx int
}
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
type workerResultMsg worker.Result
type fullDiffLoadedMsg struct {
	repoRoot string
	hash     string
	diff     git.CommitDiff
	err      error
}

// Model is the Bubble Tea state machine for gitpulse.
type Model struct {
	opts Options

	repos         []*repoState
	activeIdx     int
	cursor        int
	chronological bool // false = newest first (default), true = oldest first
	firstParent   bool

	// Search / filter state.
	searching   bool
	searchInput textinput.Model
	filterQuery string

	// Repo picker & contextual help modal state.
	pickerMode   bool
	pickerCursor int
	helpMode     bool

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
}

// NewModel creates an initialized TUI model supporting one or multiple repos.
func NewModel(opts Options) Model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = pendingIconStyle

	ti := textinput.New()
	ti.Placeholder = "输入关键词、作者、类型或风险（空格多条件，Enter 确认，Esc 清除）"
	ti.Prompt = "/ "
	ti.CharLimit = 128

	vp := viewport.New(96, 24)

	targets := opts.Repos
	if len(targets) == 0 && opts.RepoRoot != "" {
		targets = []RepoTarget{
			{
				Name:      filepath.Base(opts.RepoRoot),
				Root:      opts.RepoRoot,
				IsPrimary: true,
				Watcher:   opts.Watcher,
			},
		}
	}

	repos := make([]*repoState, 0, len(targets))
	for i, t := range targets {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = filepath.Base(t.Root)
		}
		repos = append(repos, &repoState{
			Name:       name,
			Root:       t.Root,
			IsPrimary:  t.IsPrimary || i == 0,
			Branch:     git.CurrentBranch(t.Root),
			Records:    make(map[string]store.Record),
			Pending:    make(map[string]bool),
			Errors:     make(map[string]string),
			Watcher:    t.Watcher,
			SeenHashes: make(map[string]bool),
		})
	}
	if len(repos) == 0 {
		repos = append(repos, &repoState{
			Name:       "repo",
			Root:       ".",
			IsPrimary:  true,
			Branch:     "unknown",
			Records:    make(map[string]store.Record),
			Pending:    make(map[string]bool),
			Errors:     make(map[string]string),
			SeenHashes: make(map[string]bool),
		})
	}

	return Model{
		opts:           opts,
		repos:          repos,
		activeIdx:      0,
		firstParent:    opts.FirstParent,
		searchInput:    ti,
		detailViewport: vp,
		spinner:        sp,
		width:          100,
		height:         30,
	}
}

func (m Model) activeRepo() *repoState {
	if len(m.repos) == 0 {
		return nil
	}
	if m.activeIdx < 0 || m.activeIdx >= len(m.repos) {
		return m.repos[0]
	}
	return m.repos[m.activeIdx]
}

func (m Model) findRepoByRoot(root string) (int, *repoState) {
	for i, r := range m.repos {
		if r.Root == root {
			return i, r
		}
	}
	return 0, m.activeRepo()
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.spinner.Tick,
		waitForWorker(m.opts.Pool),
	}
	for i, r := range m.repos {
		idx := i
		root := r.Root
		cmds = append(cmds, func() tea.Msg { return gitChangedMsg{repoIdx: idx} })
		if r.Watcher != nil {
			cmds = append(cmds, waitForGitChange(idx, r.Watcher))
		}
		if m.opts.FetchInterval > 0 {
			cmds = append(cmds, fetchRemoteCmd(idx, root, false))
		}
	}
	if m.opts.FetchInterval > 0 {
		cmds = append(cmds, scheduleRemoteTick(m.opts.FetchInterval))
	}
	return tea.Batch(cmds...)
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
		if msg.repoIdx >= 0 && msg.repoIdx < len(m.repos) {
			m.reloadRepo(msg.repoIdx)
			if m.repos[msg.repoIdx].Watcher != nil {
				return m, waitForGitChange(msg.repoIdx, m.repos[msg.repoIdx].Watcher)
			}
		}
		return m, nil

	case remoteTickMsg:
		var cmds []tea.Cmd
		for i, r := range m.repos {
			if !r.Fetching && !r.Pulling {
				r.Fetching = true
				cmds = append(cmds, fetchRemoteCmd(i, r.Root, false))
			}
		}
		if m.opts.FetchInterval > 0 {
			cmds = append(cmds, scheduleRemoteTick(m.opts.FetchInterval))
		}
		return m, tea.Batch(cmds...)

	case remoteStatusMsg:
		if msg.repoIdx >= 0 && msg.repoIdx < len(m.repos) {
			r := m.repos[msg.repoIdx]
			r.Fetching = false
			if msg.err != nil {
				if msg.manual && msg.repoIdx == m.activeIdx {
					m.statusMsg = fmt.Sprintf("检查远端失败 (%s): %v", r.Name, msg.err)
					m.statusErr = true
				}
			} else {
				prevBehind := r.Remote.Behind
				r.Remote = msg.status
				if msg.manual && msg.repoIdx == m.activeIdx {
					if msg.status.Behind > 0 {
						m.statusMsg = fmt.Sprintf("↓ %s 远端 (%s) 有 %d 个新提交（按 P 执行 git pull）", r.Name, msg.status.Upstream, msg.status.Behind)
					} else if msg.status.Upstream == "" {
						m.statusMsg = fmt.Sprintf("%s 当前分支未关联远端 upstream", r.Name)
					} else {
						m.statusMsg = fmt.Sprintf("✓ %s 已与远端 %s 同步", r.Name, msg.status.Upstream)
					}
					m.statusErr = false
				} else if msg.status.Behind > prevBehind && msg.status.Behind > 0 {
					m.statusMsg = fmt.Sprintf("↓ %s 远端有 %d 个新提交尚未拉取（按 P 执行 git pull）", r.Name, msg.status.Behind)
					m.statusErr = false
				}
			}
		}
		return m, nil

	case gitPullResultMsg:
		if msg.repoIdx >= 0 && msg.repoIdx < len(m.repos) {
			r := m.repos[msg.repoIdx]
			r.Pulling = false
			if msg.err != nil {
				m.statusMsg = fmt.Sprintf("git pull 失败 (%s): %v", r.Name, msg.err)
				m.statusErr = true
			} else {
				r.Remote.Behind = 0
				m.reloadRepo(msg.repoIdx)
				m.statusMsg = fmt.Sprintf("✓ %s 拉取完成，已刷新提交列表", r.Name)
				m.statusErr = false
			}
		}
		return m, nil

	case workerResultMsg:
		repoIdx, r := m.findRepoByRoot(msg.RepoRoot)
		if r != nil {
			delete(r.Pending, msg.CommitHash)
			if msg.Err != nil {
				r.Errors[msg.CommitHash] = msg.Err.Error()
				if repoIdx == m.activeIdx {
					m.statusMsg = fmt.Sprintf("总结失败 (%s): %v", shortHash(msg.CommitHash), msg.Err)
					m.statusErr = true
				}
			} else {
				delete(r.Errors, msg.CommitHash)
				r.Records[msg.CommitHash] = msg.Record
				if repoIdx == m.activeIdx {
					m.statusMsg = fmt.Sprintf("已更新摘要 %s", msg.Record.ShortHash)
					m.statusErr = false
					m.autoExportIfConfigured()
				} else {
					m.recomputeUnread(r)
					if r.UnreadHighRisk {
						m.statusMsg = fmt.Sprintf("⚠ 副仓 %s 检测到高风险提交（按 n 直达，按 p 选仓）", r.Name)
						m.statusErr = true
					}
				}
			}
			if m.detailMode && repoIdx == m.activeIdx && m.detailCommit.Hash == msg.CommitHash {
				m.refreshDetailViewportContent()
			}
		}
		return m, waitForWorker(m.opts.Pool)

	case fullDiffLoadedMsg:
		active := m.activeRepo()
		if m.detailMode && active != nil && active.Root == msg.repoRoot && m.detailCommit.Hash == msg.hash {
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
		if m.helpMode {
			switch msg.String() {
			case "?", "esc", "q", "enter", " ":
				m.helpMode = false
			}
			return m, nil
		}
		if !m.searching && msg.String() == "?" {
			m.helpMode = true
			return m, nil
		}
		if m.pickerMode {
			return m.updatePickerKey(msg)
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

func (m Model) updatePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	order := m.pickerOrder()
	switch msg.String() {
	case "esc", "p", "q":
		m.pickerMode = false
		return m, nil
	case "up", "k":
		if m.pickerCursor > 0 {
			m.pickerCursor--
		}
	case "down", "j":
		if m.pickerCursor < len(order)-1 {
			m.pickerCursor++
		}
	case "1":
		m.pickerMode = false
		m.switchRepo(0)
	case "enter":
		if m.pickerCursor >= 0 && m.pickerCursor < len(order) {
			m.pickerMode = false
			m.switchRepo(order[m.pickerCursor])
		}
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
	case "p":
		if len(m.repos) <= 1 {
			m.statusMsg = "当前仅监控 1 个仓库（可在 config.yaml 配置 repos）"
			m.statusErr = false
		} else {
			m.pickerMode = true
			m.pickerCursor = 0
		}
	case "n":
		m.jumpToNextUnread()
	case "tab", "]":
		if len(m.repos) > 1 {
			m.switchRepo((m.activeIdx + 1) % len(m.repos))
		}
	case "shift+tab", "[":
		if len(m.repos) > 1 {
			m.switchRepo((m.activeIdx - 1 + len(m.repos)) % len(m.repos))
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if len(m.repos) > 1 {
			idx := int(msg.String()[0] - '1')
			if idx >= 0 && idx < len(m.repos) {
				m.switchRepo(idx)
			}
		}
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(visible)-1 {
			m.cursor++
		}
	case "u":
		step := max(1, (m.height-14)/2)
		m.cursor = max(0, m.cursor-step)
	case "d":
		step := max(1, (m.height-14)/2)
		if len(visible) > 0 {
			m.cursor = min(len(visible)-1, m.cursor+step)
		}
	case "g":
		m.cursor = 0
	case "G":
		if len(visible) > 0 {
			m.cursor = len(visible) - 1
		}
	case "enter":
		if c, ok := m.selectedCommit(); ok {
			active := m.activeRepo()
			m.detailMode = true
			m.detailCommit = c
			m.detailLoading = true
			m.detailDiff = git.CommitDiff{}
			m.detailErr = ""
			m.resizeDetailViewport()
			m.refreshDetailViewportContent()
			m.detailViewport.GotoTop()
			return m, loadFullDiffCmd(active.Root, c.Hash)
		}
	case "y":
		if c, ok := m.selectedCommit(); ok {
			m.copyCommit(c)
		}
	case "s":
		m.chronological = !m.chronological
		for _, r := range m.repos {
			m.applySort(r)
		}
		if m.chronological {
			m.statusMsg = "排序：时间正序（最早在前）"
		} else {
			m.statusMsg = "排序：时间倒序（最新在前）"
		}
		m.statusErr = false
		m.autoExportIfConfigured()
	case "f":
		m.firstParent = !m.firstParent
		m.reloadRepo(m.activeIdx)
		if m.firstParent {
			m.statusMsg = "视图：仅主干 (--first-parent)"
		} else {
			m.statusMsg = "视图：全部提交"
		}
		m.statusErr = false
	case "r":
		if c, ok := m.selectedCommit(); ok {
			m.regenerateCommit(c)
		}
	case "R":
		m.regenerateAll()
	case "P":
		r := m.activeRepo()
		if r != nil {
			if r.Pulling {
				m.statusMsg = fmt.Sprintf("正在为 %s 执行 git pull，请稍候…", r.Name)
				m.statusErr = false
				return m, nil
			}
			r.Pulling = true
			m.statusMsg = fmt.Sprintf("正在为 %s 执行 git pull…", r.Name)
			m.statusErr = false
			return m, pullRepoCmd(m.activeIdx, r.Root)
		}
	case "F":
		var cmds []tea.Cmd
		for i, r := range m.repos {
			if !r.Fetching && !r.Pulling {
				r.Fetching = true
				cmds = append(cmds, fetchRemoteCmd(i, r.Root, true))
			}
		}
		if len(cmds) > 0 {
			m.statusMsg = "正在 fetch 检查远端更新…"
			m.statusErr = false
			return m, tea.Batch(cmds...)
		}
	case "e":
		m.manualExport()
	}

	return m, nil
}

func (m *Model) switchRepo(idx int) {
	if idx < 0 || idx >= len(m.repos) {
		return
	}
	m.activeIdx = idx
	m.cursor = 0
	m.detailMode = false
	m.filterQuery = ""
	m.searchInput.SetValue("")
	m.searching = false

	r := m.repos[idx]
	for _, c := range r.Commits {
		r.SeenHashes[c.Hash] = true
	}
	r.UnreadCount = 0
	r.UnreadHighRisk = false

	// If background summarization was disabled, queue missing summaries now that user opened this repo.
	queued := m.queueMissingSummaries(r)
	if queued > 0 {
		m.statusMsg = fmt.Sprintf("已切换到 %s，正在后台总结 %d 条提交…", r.Name, queued)
	} else {
		m.statusMsg = fmt.Sprintf("已切换到 %s (%s)", r.Name, r.Branch)
	}
	m.statusErr = false
	m.clampCursor()
}

func (m *Model) jumpToNextUnread() {
	if len(m.repos) <= 1 {
		m.statusMsg = "当前仅监控 1 个仓库（可在 config.yaml 配置 repos）"
		m.statusErr = false
		return
	}
	bestIdx := -1
	for i, r := range m.repos {
		if i == m.activeIdx || r.UnreadCount == 0 {
			continue
		}
		if bestIdx == -1 {
			bestIdx = i
			continue
		}
		best := m.repos[bestIdx]
		if r.UnreadHighRisk && !best.UnreadHighRisk {
			bestIdx = i
		} else if r.UnreadHighRisk == best.UnreadHighRisk && r.LastUpdated.After(best.LastUpdated) {
			bestIdx = i
		}
	}
	if bestIdx == -1 {
		m.statusMsg = "所有副仓均无未读更新"
		m.statusErr = false
		return
	}
	m.switchRepo(bestIdx)
}

func (m Model) pickerOrder() []int {
	indices := make([]int, len(m.repos))
	for i := range m.repos {
		indices[i] = i
	}
	slices.SortFunc(indices, func(a, b int) int {
		ra, rb := m.repos[a], m.repos[b]
		// 1. High-risk unread first
		if ra.UnreadHighRisk != rb.UnreadHighRisk {
			if ra.UnreadHighRisk {
				return -1
			}
			return 1
		}
		// 2. Any unread next
		aUnread, bUnread := ra.UnreadCount > 0, rb.UnreadCount > 0
		if aUnread != bUnread {
			if aUnread {
				return -1
			}
			return 1
		}
		// 3. Primary repo next
		if ra.IsPrimary != rb.IsPrimary {
			if ra.IsPrimary {
				return -1
			}
			return 1
		}
		// 4. Most recently updated
		if ra.LastUpdated.After(rb.LastUpdated) {
			return -1
		}
		if ra.LastUpdated.Before(rb.LastUpdated) {
			return 1
		}
		return a - b
	})
	return indices
}

func (m Model) visibleCommits() []git.Commit {
	r := m.activeRepo()
	if r == nil {
		return nil
	}
	query := strings.TrimSpace(m.filterQuery)
	if query == "" {
		return r.Commits
	}
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return r.Commits
	}

	out := make([]git.Commit, 0, len(r.Commits))
	for _, c := range r.Commits {
		if m.matchesFilter(r, c, tokens) {
			out = append(out, c)
		}
	}
	return out
}

func (m Model) matchesFilter(r *repoState, c git.Commit, tokens []string) bool {
	var b strings.Builder
	b.WriteString(c.ShortHash)
	b.WriteByte(' ')
	b.WriteString(c.Author)
	b.WriteByte(' ')
	b.WriteString(c.RawMessage())
	if rec, ok := r.Records[c.Hash]; ok {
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
	r := m.activeRepo()
	var rec store.Record
	var hasRec bool
	if r != nil {
		rec, hasRec = r.Records[c.Hash]
	}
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

func (m *Model) reloadRepo(idx int) {
	if idx < 0 || idx >= len(m.repos) {
		return
	}
	r := m.repos[idx]
	isActive := idx == m.activeIdx

	r.Branch = git.CurrentBranch(r.Root)
	commits, err := git.RecentCommits(r.Root, m.opts.Limit, m.firstParent)
	if err != nil {
		if isActive {
			m.statusMsg = fmt.Sprintf("读取 Git 失败 (%s): %v", r.Name, err)
			m.statusErr = true
		}
		return
	}

	r.Commits = commits
	m.applySort(r)
	if len(r.Commits) > 0 {
		latest := r.Commits[0].Date
		for _, c := range r.Commits {
			if c.Date.After(latest) {
				latest = c.Date
			}
		}
		r.LastUpdated = latest
	}

	hashes := make([]string, len(r.Commits))
	for i, c := range r.Commits {
		hashes[i] = c.Hash
	}

	if m.opts.Store != nil {
		_ = m.opts.Store.PruneRepo(r.Root, hashes)
		cached, err := m.opts.Store.GetMany(r.Root, hashes)
		if err == nil {
			for h, rec := range cached {
				r.Records[h] = rec
			}
		}
	}

	// On first load (or whenever viewing the active repo), mark current commits as seen.
	if !r.Initialized || isActive {
		for _, c := range r.Commits {
			r.SeenHashes[c.Hash] = true
		}
		r.Initialized = true
		r.UnreadCount = 0
		r.UnreadHighRisk = false
	} else {
		m.recomputeUnread(r)
	}

	queued := 0
	if isActive || m.opts.BackgroundSummarize {
		queued = m.queueMissingSummaries(r)
	}

	if isActive {
		m.clampCursor()
		if queued > 0 {
			m.statusMsg = fmt.Sprintf("检测到 %d 条待总结 commit，正在后台生成…", queued)
			m.statusErr = false
		} else if len(r.Commits) == 0 {
			m.statusMsg = fmt.Sprintf("仓库 %s 还没有任何 commit", r.Name)
			m.statusErr = false
		} else {
			m.statusMsg = fmt.Sprintf("已加载 %s 最近 %d 条 commit（%s）", r.Name, len(r.Commits), time.Now().Format("15:04:05"))
			m.statusErr = false
		}
		m.autoExportIfConfigured()
	} else if r.UnreadCount > 0 {
		if r.UnreadHighRisk {
			m.statusMsg = fmt.Sprintf("⚠ 副仓 %s 有 %d 条新提交（含高风险，按 n 直达，按 p 选仓）", r.Name, r.UnreadCount)
			m.statusErr = true
		} else {
			m.statusMsg = fmt.Sprintf("副仓 %s 有 %d 条新提交（按 n 直达，按 p 选仓）", r.Name, r.UnreadCount)
			m.statusErr = false
		}
	}
}

func (m *Model) recomputeUnread(r *repoState) {
	unread := 0
	highRisk := false
	for _, c := range r.Commits {
		if r.SeenHashes[c.Hash] {
			continue
		}
		unread++
		if rec, ok := r.Records[c.Hash]; ok && rec.RiskLevel == "high" {
			highRisk = true
		}
	}
	r.UnreadCount = unread
	r.UnreadHighRisk = highRisk
}

func (m *Model) queueMissingSummaries(r *repoState) int {
	if m.opts.Pool == nil {
		return 0
	}
	queued := 0
	for _, c := range r.Commits {
		if _, ok := r.Records[c.Hash]; ok {
			continue
		}
		if m.opts.Pool.SubmitForRepo(r.Root, c) {
			r.Pending[c.Hash] = true
			queued++
		}
	}
	return queued
}

func (m *Model) applySort(r *repoState) {
	slices.SortFunc(r.Commits, func(a, b git.Commit) int {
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
	r := m.activeRepo()
	if r == nil {
		return
	}
	delete(r.Records, c.Hash)
	delete(r.Errors, c.Hash)
	if m.opts.Store != nil {
		_ = m.opts.Store.Delete(r.Root, c.Hash)
	}
	if m.opts.Pool != nil && m.opts.Pool.SubmitForRepo(r.Root, c) {
		r.Pending[c.Hash] = true
		m.statusMsg = fmt.Sprintf("正在重新总结 %s…", c.ShortHash)
		m.statusErr = false
	}
}

func (m *Model) regenerateAll() {
	r := m.activeRepo()
	if r == nil {
		return
	}
	targets := m.visibleCommits()
	if len(targets) == 0 {
		return
	}
	queued := 0
	for _, c := range targets {
		delete(r.Records, c.Hash)
		delete(r.Errors, c.Hash)
		if m.opts.Store != nil {
			_ = m.opts.Store.Delete(r.Root, c.Hash)
		}
		if m.opts.Pool != nil && m.opts.Pool.SubmitForRepo(r.Root, c) {
			r.Pending[c.Hash] = true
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
	r := m.activeRepo()
	if m.opts.OutputFile == "" || r == nil || len(r.Commits) == 0 {
		return
	}
	_ = store.ExportCommits(m.opts.OutputFile, r.Root, r.Branch, r.Commits, r.Records)
}

func (m *Model) manualExport() {
	r := m.activeRepo()
	if r == nil {
		return
	}
	target := m.opts.OutputFile
	if target == "" {
		target = filepath.Join(r.Root, "gitpulse-summary.md")
	}
	if err := store.ExportCommits(target, r.Root, r.Branch, r.Commits, r.Records); err != nil {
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
