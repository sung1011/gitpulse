package tui

import (
	"fmt"
	"path/filepath"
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

// Compile-time check that lipgloss is used via styles.go.
var _ = lipgloss.Left
