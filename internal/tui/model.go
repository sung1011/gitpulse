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

type commitQA struct {
	Question string
	Answer   string
	Model    string
	Err      string
	AskedAt  time.Time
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

	// Custom AI Q&A state inside Commit detail view.
	detailAsking      bool
	askInput          textinput.Model
	detailAskLoading  bool
	detailAskReqID    int
	detailAskPendingQ string
	detailAskRepoRoot string
	detailAskHash     string
	detailQAs         map[string][]commitQA
	askPromptHistory  []string
	askHistoryIdx     int
	askDraft          string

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

	aiInput := textinput.New()
	aiInput.Placeholder = "输入想问 AI 的问题，如：有无并发/兼容风险？影响哪些调用方？(Enter 发送，↑/↓ 历史，Esc 取消)"
	aiInput.Prompt = "Ask AI > "
	aiInput.CharLimit = 500
	aiInput.Width = 76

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
		askInput:        aiInput,
		detailQAs:       make(map[string][]commitQA),
		askHistoryIdx:   -1,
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

	case askCommitResultMsg:
		key := commitQAKey(msg.repoRoot, msg.hash)
		if m.detailQAs == nil {
			m.detailQAs = make(map[string][]commitQA)
		}
		entry := commitQA{
			Question: msg.question,
			Answer:   msg.answer,
			Model:    msg.model,
			AskedAt:  time.Now(),
		}
		if msg.err != nil {
			entry.Err = msg.err.Error()
		}
		m.detailQAs[key] = append(m.detailQAs[key], entry)

		if msg.reqID == m.detailAskReqID {
			m.detailAskLoading = false
			m.detailAskPendingQ = ""
			m.detailAskRepoRoot = ""
			m.detailAskHash = ""
		}

		r := m.repoAt(m.detailRepoIdx)
		viewingSameCommit := m.detailMode && r != nil && r.Root == msg.repoRoot && m.detailCommit.Hash == msg.hash
		if viewingSameCommit {
			m.resizeDetailViewport()
			content, qaOffset := m.buildFullDetailContentWithQAOffset()
			m.detailViewport.SetContent(content)
			if qaOffset >= 0 {
				m.detailViewport.SetYOffset(qaOffset)
			}
			if msg.err != nil {
				m.statusMsg = fmt.Sprintf("AI 提问失败: %v（按 a 后按 ↑ 可重发）", msg.err)
				m.statusErr = true
			} else {
				m.statusMsg = "✓ AI 已回复（按 a 可继续追问，按 Y 复制最新回答）"
				m.statusErr = false
			}
		} else {
			if msg.err != nil {
				m.statusMsg = fmt.Sprintf("AI 提问失败 (%s): %v", shortHash(msg.hash), msg.err)
				m.statusErr = true
			} else {
				m.statusMsg = fmt.Sprintf("✓ AI 已回复 %s 的提问（按 Enter 打开详情查看）", shortHash(msg.hash))
				m.statusErr = false
			}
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
		if !m.searching && !m.detailAsking && msg.String() == "?" {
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
		if m.detailAsking {
			var cmd tea.Cmd
			m.askInput, cmd = m.askInput.Update(msg)
			return m, cmd
		}
		var cmd tea.Cmd
		m.detailViewport, cmd = m.detailViewport.Update(msg)
		return m, cmd
	}
	if m.searching {
		var cmd tea.Cmd
		m.searchInput, cmd = m.searchInput.Update(msg)
		return m, cmd
	}
	return m, nil
}

func commitQAKey(repoRoot, hash string) string {
	return repoRoot + "\x00" + hash
}

func (m Model) isViewingPendingAsk() bool {
	if !m.detailAskLoading || !m.detailMode {
		return false
	}
	r := m.repoAt(m.detailRepoIdx)
	return r != nil && r.Root == m.detailAskRepoRoot && m.detailCommit.Hash == m.detailAskHash
}

func (m Model) currentDetailQAs() []commitQA {
	r := m.repoAt(m.detailRepoIdx)
	if r == nil || m.detailQAs == nil {
		return nil
	}
	return m.detailQAs[commitQAKey(r.Root, m.detailCommit.Hash)]
}

func (m *Model) copyLatestDetailQA() {
	qas := m.currentDetailQAs()
	for i := len(qas) - 1; i >= 0; i-- {
		if qas[i].Err == "" && strings.TrimSpace(qas[i].Answer) != "" {
			text := fmt.Sprintf("Commit: %s (%s)\nQ: %s\n\nA (%s):\n%s",
				m.detailCommit.ShortHash, m.detailCommit.Subject, qas[i].Question, qas[i].Model, qas[i].Answer)
			if err := copyToClipboard(text); err != nil {
				m.statusMsg = fmt.Sprintf("复制问答失败: %v", err)
				m.statusErr = true
			} else {
				m.statusMsg = "已复制最新 AI 问答到剪贴板"
				m.statusErr = false
			}
			return
		}
	}
	m.statusMsg = "当前 commit 暂无可复制的 AI 问答（按 a 向 AI 提问）"
	m.statusErr = false
}

func (m *Model) resizeDetailViewport() {
	vpW := m.width
	if vpW < 60 {
		vpW = 60
	}
	extraBar := 0
	if m.detailAsking || m.isViewingPendingAsk() {
		extraBar = 1
	}
	vpH := m.height - 4 - extraBar
	if vpH < 8 {
		vpH = 8
	}
	m.detailViewport.Width = vpW
	m.detailViewport.Height = vpH
	inputW := vpW - 14
	if inputW < 20 {
		inputW = 20
	}
	m.askInput.Width = inputW
	if m.detailMode {
		m.refreshDetailViewportContent()
	}
}

func (m *Model) refreshDetailViewportContent() {
	m.detailViewport.SetContent(m.buildFullDetailContent())
}

// Compile-time check that lipgloss is used via styles.go.
var _ = lipgloss.Left
