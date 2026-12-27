package tui

import (
	"context"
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

	"github.com/sung1011/gitpulse/internal/ai"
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
	PrevLastViewed      time.Time
	Language            string
	Limit               int
	FirstParent         bool
	ModelName           string
	OutputFile          string
	Summarizer          ai.Summarizer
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

type listItem struct {
	repoIdx int
	commit  git.Commit
}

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

// Model is the Bubble Tea state machine for gitpulse.
type Model struct {
	opts Options

	repos         []*repoState
	activeIdx     int // -1 means virtual "0 All" cross-repo timeline; 0..N-1 are individual repos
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

	// Catch-Up briefing modal state.
	catchUpMode        bool
	catchUpLoading     bool
	catchUpSince       time.Time
	catchUpCount       int
	catchUpContent     string
	catchUpErr         string
	catchUpViewport    viewport.Model
	autoCatchUpDone    bool
	autoCatchUpWaiting bool

	// Fullscreen detail & colored diff viewport state.
	detailMode     bool
	detailRepoIdx  int
	detailCommit   git.Commit
	detailLoading  bool
	detailDiff     git.CommitDiff
	detailErr      string
	detailWrap     bool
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
	ti.Placeholder = "输入关键词、作者、仓库、类型或风险（空格多条件，Enter 确认，Esc 清除）"
	ti.Prompt = "/ "
	ti.CharLimit = 128

	vp := viewport.New(96, 24)
	cvp := viewport.New(76, 16)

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
			Branch:     "…",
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
		opts:            opts,
		repos:           repos,
		activeIdx:       0,
		firstParent:     opts.FirstParent,
		detailWrap:      true,
		searchInput:     ti,
		detailViewport:  vp,
		catchUpViewport: cvp,
		spinner:         sp,
		width:           100,
		height:          30,
	}
}

func (m Model) isAllTab() bool {
	return m.activeIdx == -1 && len(m.repos) > 1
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

func (m Model) repoAt(idx int) *repoState {
	if idx < 0 || idx >= len(m.repos) {
		return m.activeRepo()
	}
	return m.repos[idx]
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
		// Initial repo load runs asynchronously without re-arming a duplicate watcher listener.
		cmds = append(cmds, m.loadRepoCmd(idx, true))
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
		m.resizeCatchUpViewport()
		if m.catchUpMode && !m.catchUpLoading {
			m.catchUpViewport.SetContent(m.buildCatchUpBody())
		}
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case lastViewedSavedMsg:
		return m, nil

	case gitChangedMsg:
		// Only fired by fsnotify watcher: launch async repo reload and re-arm strictly one watcher listener.
		var cmds []tea.Cmd
		if msg.repoIdx >= 0 && msg.repoIdx < len(m.repos) {
			cmds = append(cmds, m.loadRepoCmd(msg.repoIdx, true))
			if m.repos[msg.repoIdx].Watcher != nil {
				cmds = append(cmds, waitForGitChange(msg.repoIdx, m.repos[msg.repoIdx].Watcher))
			}
		}
		return m, tea.Batch(cmds...)

	case repoLoadedMsg:
		var cmds []tea.Cmd
		if cmd := m.applyRepoLoaded(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.maybeAutoTriggerCatchUp(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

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
				if msg.manual && (msg.repoIdx == m.activeIdx || m.isAllTab()) {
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
				m.statusMsg = fmt.Sprintf("✓ %s 拉取完成，正在刷新提交列表…", r.Name)
				m.statusErr = false
				return m, m.loadRepoCmd(msg.repoIdx, false)
			}
		}
		return m, nil

	case catchUpReadyTimeoutMsg:
		if m.autoCatchUpWaiting {
			m.autoCatchUpWaiting = false
			commits := m.collectCatchUpCommits(m.opts.PrevLastViewed)
			if len(commits) > 0 {
				return m, m.startCatchUp(m.opts.PrevLastViewed, commits)
			}
		}
		return m, nil

	case catchUpResultMsg:
		m.catchUpLoading = false
		if msg.err != nil {
			m.catchUpErr = msg.err.Error()
			m.catchUpContent = ""
		} else {
			m.catchUpErr = ""
			m.catchUpContent = msg.content
		}
		m.resizeCatchUpViewport()
		m.catchUpViewport.SetContent(m.buildCatchUpBody())
		m.catchUpViewport.GotoTop()
		return m, nil

	case workerResultMsg:
		var cmds []tea.Cmd
		repoIdx, r := m.findRepoByRoot(msg.RepoRoot)
		if r != nil {
			delete(r.Pending, msg.CommitHash)
			if msg.Err != nil {
				r.Errors[msg.CommitHash] = msg.Err.Error()
				if msg.CircuitOpen {
					m.statusMsg = "⚠ AI 连续触发限流 (429)，后台队列已自动暂停（稍候按 r/R 恢复）"
					m.statusErr = true
				} else if repoIdx == m.activeIdx || m.isAllTab() {
					m.statusMsg = fmt.Sprintf("总结失败 (%s): %v", shortHash(msg.CommitHash), msg.Err)
					m.statusErr = true
				}
			} else {
				delete(r.Errors, msg.CommitHash)
				r.Records[msg.CommitHash] = msg.Record
				if repoIdx == m.activeIdx || m.isAllTab() {
					m.statusMsg = fmt.Sprintf("已更新摘要 %s", msg.Record.ShortHash)
					m.statusErr = false
					m.autoExportIfConfigured()
				} else {
					m.recomputeUnread(r)
					if r.UnreadHighRisk {
						m.statusMsg = fmt.Sprintf("⚠ 副仓 %s 检测到高风险提交（按 n 直达）", r.Name)
						m.statusErr = true
					}
				}
			}
			if m.detailMode && m.detailRepoIdx == repoIdx && m.detailCommit.Hash == msg.CommitHash {
				m.refreshDetailViewportContent()
			}
		}
		if m.autoCatchUpWaiting && !m.hasPendingCatchUpCommits(m.opts.PrevLastViewed) {
			m.autoCatchUpWaiting = false
			commits := m.collectCatchUpCommits(m.opts.PrevLastViewed)
			if len(commits) > 0 {
				cmds = append(cmds, m.startCatchUp(m.opts.PrevLastViewed, commits))
			}
		}
		cmds = append(cmds, waitForWorker(m.opts.Pool))
		return m, tea.Batch(cmds...)

	case fullDiffLoadedMsg:
		r := m.repoAt(m.detailRepoIdx)
		if m.detailMode && r != nil && r.Root == msg.repoRoot && m.detailCommit.Hash == msg.hash {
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
		if m.catchUpMode {
			return m.updateCatchUpKey(msg)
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

	if m.catchUpMode {
		var cmd tea.Cmd
		m.catchUpViewport, cmd = m.catchUpViewport.Update(msg)
		return m, cmd
	}
	if m.detailMode {
		var cmd tea.Cmd
		m.detailViewport, cmd = m.detailViewport.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m Model) updateCatchUpKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "c", "q", "enter":
		m.catchUpMode = false
		return m, saveLastViewedCmd(m.opts.Store, time.Now())
	case "r":
		if m.catchUpLoading || m.opts.Summarizer == nil {
			return m, nil
		}
		since := m.catchUpSince
		if since.IsZero() {
			since = time.Now().Add(-24 * time.Hour)
		}
		commits := m.collectCatchUpCommits(since)
		if len(commits) == 0 {
			m.statusMsg = "当前时间窗口内暂无提交可刷新"
			m.statusErr = false
			return m, nil
		}
		return m, m.startCatchUp(since, commits)
	case "y":
		if m.catchUpContent != "" {
			if err := copyToClipboard(m.catchUpContent); err != nil {
				m.statusMsg = fmt.Sprintf("复制失败: %v", err)
				m.statusErr = true
			} else {
				m.statusMsg = "已复制 Catch-Up 简报到剪贴板"
				m.statusErr = false
			}
		}
		return m, nil
	case "g":
		m.catchUpViewport.GotoTop()
		return m, nil
	case "G":
		m.catchUpViewport.GotoBottom()
		return m, nil
	}
	var cmd tea.Cmd
	m.catchUpViewport, cmd = m.catchUpViewport.Update(msg)
	return m, cmd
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
	case "0":
		if len(m.repos) > 1 {
			m.pickerMode = false
			m.switchRepo(-1)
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
	case "w":
		m.detailWrap = !m.detailWrap
		m.refreshDetailViewportContent()
		if m.detailWrap {
			m.statusMsg = "Diff 自动换行：开"
		} else {
			m.statusMsg = "Diff 自动换行：关"
		}
		m.statusErr = false
		return m, nil
	case "y":
		m.copyCommit(m.detailRepoIdx, m.detailCommit)
		return m, nil
	case "r":
		m.regenerateCommit(m.detailRepoIdx, m.detailCommit)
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
	visible := m.visibleItems()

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
	case "c":
		return m, m.triggerManualCatchUp()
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
			// Cycle: -1 (0 All) -> 0 -> 1 -> ... -> N-1 -> -1
			next := m.activeIdx + 1
			if next >= len(m.repos) {
				next = -1
			}
			m.switchRepo(next)
		}
	case "shift+tab", "[":
		if len(m.repos) > 1 {
			prev := m.activeIdx - 1
			if prev < -1 {
				prev = len(m.repos) - 1
			}
			m.switchRepo(prev)
		}
	case "0":
		if len(m.repos) > 1 {
			m.switchRepo(-1)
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
		if item, ok := m.selectedItem(); ok {
			r := m.repoAt(item.repoIdx)
			m.detailMode = true
			m.detailRepoIdx = item.repoIdx
			m.detailCommit = item.commit
			m.detailLoading = true
			m.detailDiff = git.CommitDiff{}
			m.detailErr = ""
			m.resizeDetailViewport()
			m.refreshDetailViewportContent()
			m.detailViewport.GotoTop()
			return m, loadFullDiffCmd(r.Root, item.commit.Hash)
		}
	case "y":
		if item, ok := m.selectedItem(); ok {
			m.copyCommit(item.repoIdx, item.commit)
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
		if m.firstParent {
			m.statusMsg = "视图：仅主干 (--first-parent)，正在刷新…"
		} else {
			m.statusMsg = "视图：全部提交，正在刷新…"
		}
		m.statusErr = false
		if m.isAllTab() {
			var cmds []tea.Cmd
			for i := range m.repos {
				cmds = append(cmds, m.loadRepoCmd(i, false))
			}
			return m, tea.Batch(cmds...)
		}
		return m, m.loadRepoCmd(m.activeIdx, false)
	case "r":
		if item, ok := m.selectedItem(); ok {
			m.regenerateCommit(item.repoIdx, item.commit)
		}
	case "R":
		m.regenerateAll()
	case "P":
		targetIdx := m.activeIdx
		if m.isAllTab() {
			if item, ok := m.selectedItem(); ok {
				targetIdx = item.repoIdx
			} else {
				targetIdx = 0
			}
		}
		r := m.repoAt(targetIdx)
		if r != nil {
			if r.Pulling {
				m.statusMsg = fmt.Sprintf("正在为 %s 执行 git pull，请稍候…", r.Name)
				m.statusErr = false
				return m, nil
			}
			r.Pulling = true
			m.statusMsg = fmt.Sprintf("正在为 %s 执行 git pull…", r.Name)
			m.statusErr = false
			return m, pullRepoCmd(targetIdx, r.Root)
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

func catchUpWaitTimeoutCmd(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg {
		return catchUpReadyTimeoutMsg{}
	})
}

func (m Model) hasPendingCatchUpCommits(since time.Time) bool {
	if since.IsZero() {
		return false
	}
	for _, r := range m.repos {
		for _, c := range r.Commits {
			if c.Date.After(since) && r.Pending[c.Hash] {
				return true
			}
		}
	}
	return false
}

func (m *Model) maybeAutoTriggerCatchUp() tea.Cmd {
	if m.autoCatchUpDone {
		return nil
	}
	for _, r := range m.repos {
		if !r.Initialized {
			return nil
		}
	}
	m.autoCatchUpDone = true

	if m.opts.Summarizer == nil || m.opts.PrevLastViewed.IsZero() {
		return saveLastViewedCmd(m.opts.Store, time.Now())
	}
	commits := m.collectCatchUpCommits(m.opts.PrevLastViewed)
	if len(commits) == 0 {
		return saveLastViewedCmd(m.opts.Store, time.Now())
	}
	// If new commits are currently being summarized by AI, wait briefly (up to 6s) for richer Catch-Up summaries.
	if m.hasPendingCatchUpCommits(m.opts.PrevLastViewed) {
		m.autoCatchUpWaiting = true
		m.statusMsg = fmt.Sprintf("检测到 %d 条新提交，正在等待 AI 摘要就绪后生成 Catch-Up 简报…（按 c 立即查看）", len(commits))
		m.statusErr = false
		return catchUpWaitTimeoutCmd(6 * time.Second)
	}
	return m.startCatchUp(m.opts.PrevLastViewed, commits)
}

func (m *Model) triggerManualCatchUp() tea.Cmd {
	m.autoCatchUpWaiting = false
	if m.opts.Summarizer == nil {
		m.statusMsg = "AI 客户端未初始化，无法生成简报"
		m.statusErr = true
		return nil
	}
	since := m.opts.PrevLastViewed
	var commits []ai.CatchUpCommit
	if !since.IsZero() {
		commits = m.collectCatchUpCommits(since)
	}
	if len(commits) == 0 {
		since = time.Now().Add(-24 * time.Hour)
		commits = m.collectCatchUpCommits(since)
	}
	if len(commits) == 0 {
		m.statusMsg = "上次查看后及最近 24 小时内暂无新提交"
		m.statusErr = false
		return nil
	}
	return m.startCatchUp(since, commits)
}

func (m *Model) startCatchUp(since time.Time, commits []ai.CatchUpCommit) tea.Cmd {
	m.catchUpMode = true
	m.catchUpLoading = true
	m.catchUpSince = since
	m.catchUpCount = len(commits)
	m.catchUpContent = ""
	m.catchUpErr = ""
	m.resizeCatchUpViewport()
	m.catchUpViewport.SetContent(m.buildCatchUpBody())
	m.catchUpViewport.GotoTop()

	return generateCatchUpCmd(m.opts.Summarizer, ai.CatchUpRequest{
		Since:    since,
		Commits:  commits,
		Language: m.opts.Language,
	})
}

func (m Model) collectCatchUpCommits(since time.Time) []ai.CatchUpCommit {
	var out []ai.CatchUpCommit
	for _, r := range m.repos {
		for _, c := range r.Commits {
			if !c.Date.After(since) {
				continue
			}
			entry := ai.CatchUpCommit{
				RepoName:  r.Name,
				ShortHash: c.ShortHash,
				Author:    c.Author,
				Date:      c.Date,
				Subject:   c.Subject,
			}
			if rec, ok := r.Records[c.Hash]; ok {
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

func (m *Model) switchRepo(idx int) {
	if idx == -1 && len(m.repos) > 1 {
		m.activeIdx = -1
		m.cursor = 0
		m.detailMode = false
		m.filterQuery = ""
		m.searchInput.SetValue("")
		m.searching = false
		m.statusMsg = fmt.Sprintf("已切换到 0 All 跨仓全局时间轴（共 %d 个仓库）", len(m.repos))
		m.statusErr = false
		m.clampCursor()
		return
	}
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
		if ra.UnreadHighRisk != rb.UnreadHighRisk {
			if ra.UnreadHighRisk {
				return -1
			}
			return 1
		}
		aUnread, bUnread := ra.UnreadCount > 0, rb.UnreadCount > 0
		if aUnread != bUnread {
			if aUnread {
				return -1
			}
			return 1
		}
		if ra.IsPrimary != rb.IsPrimary {
			if ra.IsPrimary {
				return -1
			}
			return 1
		}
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

func (m Model) allItems() []listItem {
	if m.isAllTab() {
		total := 0
		for _, r := range m.repos {
			total += len(r.Commits)
		}
		merged := make([]listItem, 0, total)
		for i, r := range m.repos {
			for _, c := range r.Commits {
				merged = append(merged, listItem{repoIdx: i, commit: c})
			}
		}
		slices.SortFunc(merged, func(a, b listItem) int {
			if m.chronological {
				if a.commit.Date.Before(b.commit.Date) {
					return -1
				}
				if a.commit.Date.After(b.commit.Date) {
					return 1
				}
				return 0
			}
			if a.commit.Date.After(b.commit.Date) {
				return -1
			}
			if a.commit.Date.Before(b.commit.Date) {
				return 1
			}
			return 0
		})
		capLimit := max(m.opts.Limit, 30)
		if len(merged) > capLimit {
			merged = merged[:capLimit]
		}
		return merged
	}

	r := m.activeRepo()
	if r == nil {
		return nil
	}
	items := make([]listItem, len(r.Commits))
	for i, c := range r.Commits {
		items[i] = listItem{repoIdx: m.activeIdx, commit: c}
	}
	return items
}

func (m Model) visibleItems() []listItem {
	items := m.allItems()
	query := strings.TrimSpace(m.filterQuery)
	if query == "" {
		return items
	}
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return items
	}

	out := make([]listItem, 0, len(items))
	for _, it := range items {
		r := m.repoAt(it.repoIdx)
		if r != nil && m.matchesFilter(r, it.commit, tokens) {
			out = append(out, it)
		}
	}
	return out
}

// visibleCommits returns commits for the active view (helper kept for compatibility/tests).
func (m Model) visibleCommits() []git.Commit {
	items := m.visibleItems()
	out := make([]git.Commit, len(items))
	for i, it := range items {
		out[i] = it.commit
	}
	return out
}

func (m Model) matchesFilter(r *repoState, c git.Commit, tokens []string) bool {
	var b strings.Builder
	b.WriteString(r.Name)
	b.WriteByte(' ')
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

func (m Model) selectedItem() (listItem, bool) {
	visible := m.visibleItems()
	if len(visible) == 0 || m.cursor < 0 || m.cursor >= len(visible) {
		return listItem{}, false
	}
	return visible[m.cursor], true
}

func (m *Model) clampCursor() {
	visible := m.visibleItems()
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

func (m *Model) resizeCatchUpViewport() {
	boxW := min(m.width-8, 86)
	if boxW < 52 {
		boxW = 52
	}
	vpH := min(m.height-10, 22)
	if vpH < 8 {
		vpH = 8
	}
	m.catchUpViewport.Width = boxW - 6
	m.catchUpViewport.Height = vpH
}

func (m *Model) refreshDetailViewportContent() {
	m.detailViewport.SetContent(m.buildFullDetailContent())
}

func (m *Model) copyCommit(repoIdx int, c git.Commit) {
	r := m.repoAt(repoIdx)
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

func (m *Model) applyRepoLoaded(msg repoLoadedMsg) tea.Cmd {
	idx := msg.repoIdx
	if idx < 0 || idx >= len(m.repos) {
		return nil
	}
	r := m.repos[idx]
	isActive := idx == m.activeIdx
	wasInitialized := r.Initialized

	if msg.branch != "" {
		r.Branch = msg.branch
	}
	if msg.err != nil {
		if isActive {
			m.statusMsg = fmt.Sprintf("读取 Git 失败 (%s): %v", r.Name, msg.err)
			m.statusErr = true
		}
		r.Initialized = true
		return nil
	}

	r.Commits = msg.commits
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

	for h, rec := range msg.cached {
		r.Records[h] = rec
	}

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
		if msg.showToast {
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
		}
		m.autoExportIfConfigured()
		if wasInitialized {
			return saveLastViewedCmd(m.opts.Store, time.Now())
		}
	} else if r.UnreadCount > 0 {
		if r.UnreadHighRisk {
			m.statusMsg = fmt.Sprintf("⚠ 副仓 %s 有 %d 条新提交（含高风险，按 n 直达）", r.Name, r.UnreadCount)
			m.statusErr = true
		} else {
			m.statusMsg = fmt.Sprintf("副仓 %s 有 %d 条新提交（按 n 直达）", r.Name, r.UnreadCount)
			m.statusErr = false
		}
	}
	return nil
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

func (m *Model) regenerateCommit(repoIdx int, c git.Commit) {
	r := m.repoAt(repoIdx)
	if r == nil {
		return
	}
	delete(r.Records, c.Hash)
	delete(r.Errors, c.Hash)
	if m.opts.Store != nil {
		_ = m.opts.Store.Delete(r.Root, c.Hash)
	}
	if m.opts.Pool != nil {
		m.opts.Pool.Resume()
		if m.opts.Pool.SubmitForRepo(r.Root, c) {
			r.Pending[c.Hash] = true
			m.statusMsg = fmt.Sprintf("正在重新总结 %s…", c.ShortHash)
			m.statusErr = false
		}
	}
}

func (m *Model) regenerateAll() {
	targets := m.visibleItems()
	if len(targets) == 0 {
		return
	}
	if m.opts.Pool != nil {
		m.opts.Pool.Resume()
	}
	queued := 0
	for _, it := range targets {
		r := m.repoAt(it.repoIdx)
		if r == nil {
			continue
		}
		delete(r.Records, it.commit.Hash)
		delete(r.Errors, it.commit.Hash)
		if m.opts.Store != nil {
			_ = m.opts.Store.Delete(r.Root, it.commit.Hash)
		}
		if m.opts.Pool != nil && m.opts.Pool.SubmitForRepo(r.Root, it.commit) {
			r.Pending[it.commit.Hash] = true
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

func (m Model) buildMergedExportItems() ([]string, []store.MergedExportItem) {
	names := make([]string, len(m.repos))
	for i, r := range m.repos {
		names[i] = r.Name
	}
	visible := m.visibleItems()
	items := make([]store.MergedExportItem, 0, len(visible))
	for _, it := range visible {
		r := m.repoAt(it.repoIdx)
		if r == nil {
			continue
		}
		rec, ok := r.Records[it.commit.Hash]
		items = append(items, store.MergedExportItem{
			RepoName:  r.Name,
			Commit:    it.commit,
			Record:    rec,
			HasRecord: ok,
		})
	}
	return names, items
}

func (m *Model) autoExportIfConfigured() {
	if m.opts.OutputFile == "" {
		return
	}
	if m.isAllTab() {
		names, items := m.buildMergedExportItems()
		if len(items) == 0 {
			return
		}
		_ = store.ExportMergedCommits(m.opts.OutputFile, names, items)
		return
	}
	r := m.activeRepo()
	if r == nil || len(r.Commits) == 0 {
		return
	}
	_ = store.ExportCommits(m.opts.OutputFile, r.Root, r.Branch, r.Commits, r.Records)
}

func (m *Model) manualExport() {
	if m.isAllTab() {
		target := m.opts.OutputFile
		if target == "" {
			baseDir := "."
			if len(m.repos) > 0 && m.repos[0].Root != "" {
				baseDir = m.repos[0].Root
			}
			target = filepath.Join(baseDir, "gitpulse-all-summary.md")
		}
		names, items := m.buildMergedExportItems()
		if err := store.ExportMergedCommits(target, names, items); err != nil {
			m.statusMsg = fmt.Sprintf("导出跨仓时间轴失败: %v", err)
			m.statusErr = true
			return
		}
		m.statusMsg = fmt.Sprintf("已导出 0 All 跨仓时间轴到 %s", target)
		m.statusErr = false
		return
	}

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
