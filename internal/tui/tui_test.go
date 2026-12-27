package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
)

func sampleModel() Model {
	now := time.Now()
	m := NewModel(Options{
		RepoRoot:  "/tmp/demo",
		Limit:     20,
		ModelName: "gemini-2.5-flash",
	})
	r := m.activeRepo()
	r.Commits = []git.Commit{
		{Hash: "1111111111111111", ShortHash: "1111111", Author: "Alice", Date: now, Subject: "feat: login"},
		{Hash: "2222222222222222", ShortHash: "2222222", Author: "Bob", Date: now.Add(-time.Hour), Subject: "fix: payment timeout"},
		{Hash: "3333333333333333", ShortHash: "3333333", Author: "Alice", Date: now.Add(-2 * time.Hour), Subject: "docs: update readme"},
	}
	r.Records["1111111111111111"] = store.Record{
		CommitHash: "1111111111111111",
		ShortHash:  "1111111",
		ChangeType: "feat",
		RiskLevel:  "high",
		RiskReason: "修改鉴权逻辑",
		Brief:      "新增 JWT 鉴权登录接口",
		Details:    []string{"校验令牌有效期", "补充登录单元测试"},
		Model:      "gemini-2.5-flash",
	}
	r.Records["2222222222222222"] = store.Record{
		CommitHash: "2222222222222222",
		ShortHash:  "2222222",
		ChangeType: "fix",
		RiskLevel:  "medium",
		Brief:      "修复支付回调超时重试问题",
		Model:      "gemini-2.5-flash",
	}
	return m
}

func TestSearchFilter(t *testing.T) {
	m := sampleModel()

	// Filter by risk level.
	m.filterQuery = "high"
	if v := m.visibleCommits(); len(v) != 1 || v[0].ShortHash != "1111111" {
		t.Fatalf("expected risk filter 'high' to match 1111111, got %+v", v)
	}

	// Filter by AI summary keyword + author.
	m.filterQuery = "alice 鉴权"
	visible := m.visibleCommits()
	if len(visible) != 1 || visible[0].ShortHash != "1111111" {
		t.Fatalf("expected only commit 1111111, got %+v", visible)
	}

	// Filter by author only.
	m.filterQuery = "alice"
	visible = m.visibleCommits()
	if len(visible) != 2 {
		t.Fatalf("expected 2 commits by Alice, got %d", len(visible))
	}

	// Filter by raw subject.
	m.filterQuery = "payment"
	visible = m.visibleCommits()
	if len(visible) != 1 || visible[0].ShortHash != "2222222" {
		t.Fatalf("expected commit 2222222, got %+v", visible)
	}

	// Interactive '/' -> type -> Enter -> Esc clears filter.
	m.filterQuery = ""
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	m = updated.(Model)
	if !m.searching {
		t.Fatal("expected searching=true after pressing /")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("bob")})
	m = updated.(Model)
	if m.filterQuery != "bob" || len(m.visibleCommits()) != 1 {
		t.Fatalf("expected live filter 'bob' to match 1 commit, query=%q len=%d", m.filterQuery, len(m.visibleCommits()))
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	if m.searching || m.filterQuery != "bob" {
		t.Fatalf("expected Enter to lock filter 'bob' and exit input mode")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.filterQuery != "" || len(m.visibleCommits()) != 3 {
		t.Fatalf("expected Esc to clear filter, query=%q len=%d", m.filterQuery, len(m.visibleCommits()))
	}
}

func TestCopyCommitToClipboard(t *testing.T) {
	orig := copyToClipboard
	defer func() { copyToClipboard = orig }()

	var copied string
	copyToClipboard = func(text string) error {
		copied = text
		return nil
	}

	m := sampleModel()
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = updated.(Model)

	if !strings.Contains(copied, "1111111 新增 JWT 鉴权登录接口") || !strings.Contains(copied, "- 校验令牌有效期") {
		t.Fatalf("unexpected copied text: %q", copied)
	}
	if m.statusErr || !strings.Contains(m.statusMsg, "已复制 1111111") {
		t.Fatalf("unexpected status: msg=%q err=%v", m.statusMsg, m.statusErr)
	}

	// Commit without AI summary falls back to shortHash + raw subject.
	m.cursor = 2
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	_ = updated.(Model)
	if copied != "3333333 docs: update readme" {
		t.Fatalf("unexpected fallback copied text: %q", copied)
	}
}

func TestFullscreenDetailAndColoredDiff(t *testing.T) {
	m := sampleModel()

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	if !m.detailMode || !m.detailLoading || cmd == nil {
		t.Fatalf("expected detailMode=true, detailLoading=true, and async load cmd")
	}

	// Simulate full diff loaded.
	updated, _ = m.Update(fullDiffLoadedMsg{
		repoRoot: "/tmp/demo",
		hash:     "1111111111111111",
		diff: git.CommitDiff{
			Stat: "auth.go | 10 ++++++++++\n 1 file changed, 10 insertions(+)",
			Diff: "diff --git a/auth.go b/auth.go\n@@ -1,2 +1,4 @@\n+func Verify() {}\n-func Old() {}",
		},
	})
	m = updated.(Model)
	if m.detailLoading {
		t.Fatal("expected detailLoading=false after fullDiffLoadedMsg")
	}

	view := m.View()
	if !strings.Contains(view, "Commit 详情 · demo · 1111111") || !strings.Contains(view, "auth.go") || !strings.Contains(view, "Verify") {
		t.Fatalf("expected fullscreen detail view to render commit info and diff, got:\n%s", view)
	}

	// Esc exits detail mode back to list.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.detailMode {
		t.Fatal("expected Esc to exit detailMode")
	}
}

func TestRegenerateAll(t *testing.T) {
	m := sampleModel()
	if len(m.activeRepo().Records) != 2 {
		t.Fatalf("expected 2 cached records initially, got %d", len(m.activeRepo().Records))
	}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("R")})
	m = updated.(Model)
	if len(m.activeRepo().Records) != 0 {
		t.Fatalf("expected all cached records cleared on R, got %d", len(m.activeRepo().Records))
	}
}

func TestMultiRepoUnreadPulseAndPicker(t *testing.T) {
	now := time.Now()
	m := NewModel(Options{
		Repos: []RepoTarget{
			{Name: "server", Root: "/tmp/server", IsPrimary: true},
			{Name: "client", Root: "/tmp/client", IsPrimary: false},
			{Name: "proto", Root: "/tmp/proto", IsPrimary: false},
		},
		ModelName: "gemini-2.5-flash",
	})

	// Simulate unread commits in client (normal) and proto (high risk).
	m.repos[0].Commits = []git.Commit{{Hash: "s1", ShortHash: "s1", Date: now, Subject: "server init"}}
	m.repos[1].Commits = []git.Commit{
		{Hash: "c1", ShortHash: "c1", Date: now, Subject: "client feat"},
		{Hash: "c2", ShortHash: "c2", Date: now.Add(-time.Minute), Subject: "client fix"},
	}
	m.repos[1].UnreadCount = 2
	m.repos[2].Commits = []git.Commit{{Hash: "p1", ShortHash: "p1", Date: now, Subject: "proto breaking"}}
	m.repos[2].Records["p1"] = store.Record{CommitHash: "p1", ShortHash: "p1", ChangeType: "feat", RiskLevel: "high", Brief: "修改协议字段"}
	m.repos[2].UnreadCount = 1
	m.repos[2].UnreadHighRisk = true

	// Tab bar should show numbered tabs and unread badges while staying on primary server.
	view := m.View()
	if !strings.Contains(view, "1 server") || !strings.Contains(view, "2 client ●+2") || !strings.Contains(view, "3 proto ⚠+1") {
		t.Fatalf("expected tab bar with unread badges for client and proto, got:\n%s", view)
	}

	// Pressing Tab switches to next tab (client) and clears its unread count.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(Model)
	if m.activeRepo().Name != "client" || m.repos[1].UnreadCount != 0 {
		t.Fatalf("expected Tab to switch to client and clear unread, active=%s unread=%d", m.activeRepo().Name, m.repos[1].UnreadCount)
	}

	// Pressing '3' jumps directly to tab 3 (proto) and clears its unread count.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	m = updated.(Model)
	if m.activeRepo().Name != "proto" || m.repos[2].UnreadCount != 0 {
		t.Fatalf("expected '3' to jump to proto and clear unread, active=%s unread=%d", m.activeRepo().Name, m.repos[2].UnreadCount)
	}

	// Pressing '1' jumps back to tab 1 (server).
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	m = updated.(Model)
	if m.activeRepo().Name != "server" {
		t.Fatalf("expected '1' to return to primary server, active=%s", m.activeRepo().Name)
	}

	// Re-mark client unread and verify 'n' jumps directly to unread repo.
	m.repos[1].UnreadCount = 2
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	m = updated.(Model)
	if m.activeRepo().Name != "client" || m.repos[1].UnreadCount != 0 {
		t.Fatalf("expected 'n' to jump to unread client, active=%s unread=%d", m.activeRepo().Name, m.repos[1].UnreadCount)
	}

	// Pressing 'p' still opens Repo Picker modal.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	m = updated.(Model)
	if !m.pickerMode || !strings.Contains(m.View(), "切换监控仓库") {
		t.Fatalf("expected 'p' to open pickerMode")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.pickerMode {
		t.Fatal("expected Esc to close pickerMode")
	}
}

func TestContextualHelpModal(t *testing.T) {
	m := sampleModel()

	// 1. Help in main list view.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	m = updated.(Model)
	if !m.helpMode || !strings.Contains(m.View(), "快捷键帮助 · 主列表视图") {
		t.Fatalf("expected list help modal, helpMode=%v", m.helpMode)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.helpMode {
		t.Fatal("expected Esc to close help modal")
	}

	// 2. Help in fullscreen detail view.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	m = updated.(Model)
	if !m.helpMode || !strings.Contains(m.View(), "快捷键帮助 · 全屏 Commit 详情与彩色 Diff") {
		t.Fatalf("expected detail help modal, helpMode=%v", m.helpMode)
	}
	// Closing help returns to detailMode, not list view.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	m = updated.(Model)
	if m.helpMode || !m.detailMode {
		t.Fatalf("expected closing help to stay in detailMode, help=%v detail=%v", m.helpMode, m.detailMode)
	}
}

func TestRemoteBehindBannerAndPull(t *testing.T) {
	m := sampleModel()

	// Receive remoteStatusMsg indicating 3 commits behind origin/main.
	updated, _ := m.Update(remoteStatusMsg{
		repoIdx: 0,
		status:  git.RemoteStatus{Upstream: "origin/main", Behind: 3},
	})
	m = updated.(Model)

	view := m.View()
	if !strings.Contains(view, "origin/main") || !strings.Contains(view, "3 个新提交") || !strings.Contains(view, "按 P 执行 git pull") {
		t.Fatalf("expected remote update banner in view, got:\n%s", view)
	}

	// Press 'P' to trigger async git pull.
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("P")})
	m = updated.(Model)
	if !m.activeRepo().Pulling || cmd == nil {
		t.Fatalf("expected Pulling=true and non-nil pull cmd on P")
	}

	// Simulate pull completion.
	updated, _ = m.Update(gitPullResultMsg{repoIdx: 0, output: "Updating..."})
	m = updated.(Model)
	if m.activeRepo().Pulling || m.activeRepo().Remote.Behind != 0 {
		t.Fatalf("expected Pulling=false and Behind=0 after pull result, pulling=%v behind=%d",
			m.activeRepo().Pulling, m.activeRepo().Remote.Behind)
	}
}

func TestAllTabGlobalTimelineAndCatchUp(t *testing.T) {
	now := time.Now()
	prev := now.Add(-30 * time.Minute)
	m := NewModel(Options{
		Repos: []RepoTarget{
			{Name: "server", Root: "/tmp/server", IsPrimary: true},
			{Name: "client", Root: "/tmp/client", IsPrimary: false},
			{Name: "proto", Root: "/tmp/proto", IsPrimary: false},
		},
		PrevLastViewed: prev,
		Summarizer:     &ai.MockClient{},
		ModelName:      "mock-ai",
		Limit:          20,
	})

	m.repos[0].Commits = []git.Commit{{Hash: "s1", ShortHash: "s1", Author: "Alice", Date: now.Add(-10 * time.Minute), Subject: "feat: server api"}}
	m.repos[0].Initialized = true
	m.repos[1].Commits = []git.Commit{{Hash: "c1", ShortHash: "c1", Author: "Bob", Date: now.Add(-2 * time.Hour), Subject: "fix: old client"}}
	m.repos[1].Initialized = true
	m.repos[2].Commits = []git.Commit{{Hash: "p1", ShortHash: "p1", Author: "Carol", Date: now.Add(-2 * time.Minute), Subject: "feat: proto breaking"}}
	m.repos[2].Records["p1"] = store.Record{CommitHash: "p1", ShortHash: "p1", ChangeType: "feat", RiskLevel: "high", Brief: "修改协议结构"}
	m.repos[2].Initialized = true

	// 1. Switch to 0 All global timeline via '0' key.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("0")})
	m = updated.(Model)
	if !m.isAllTab() {
		t.Fatal("expected '0' to switch to 0 All tab")
	}
	items := m.visibleItems()
	if len(items) != 3 || items[0].commit.ShortHash != "p1" || items[1].commit.ShortHash != "s1" || items[2].commit.ShortHash != "c1" {
		t.Fatalf("expected merged chronological order p1, s1, c1; got %+v", items)
	}
	view := m.View()
	if !strings.Contains(view, "0 All") || !strings.Contains(view, "[proto]") || !strings.Contains(view, "[server]") {
		t.Fatalf("expected 0 All tab and repo badges in view, got:\n%s", view)
	}

	// 2. Auto Catch-Up triggers for commits newer than PrevLastViewed (p1 & s1 = 2 commits).
	cmd := m.maybeAutoTriggerCatchUp()
	if !m.catchUpMode || m.catchUpCount != 2 || cmd == nil {
		t.Fatalf("expected auto catch-up with 2 commits, mode=%v count=%d cmd=%v", m.catchUpMode, m.catchUpCount, cmd != nil)
	}
	resMsg := cmd()
	updated, _ = m.Update(resMsg)
	m = updated.(Model)
	if m.catchUpLoading || !strings.Contains(m.catchUpContent, "[proto]") || !strings.Contains(m.catchUpContent, "[server]") {
		t.Fatalf("expected generated catch-up briefing content, loading=%v content=%q", m.catchUpLoading, m.catchUpContent)
	}

	// Esc closes Catch-Up modal.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.catchUpMode {
		t.Fatal("expected Esc to close catchUpMode")
	}
}

func TestWrapTextAndAsyncRepoLoaded(t *testing.T) {
	// 1. CJK soft wrap should split lines exceeding maxWidth without losing text.
	longLine := "这是一段非常长的中文简报测试文本用于验证弹窗内自动换行逻辑不会截断右侧内容"
	wrapped := wrapText(longLine, 20)
	parts := strings.Split(wrapped, "\n")
	if len(parts) < 3 {
		t.Fatalf("expected wrapped into >=3 lines, got %d: %q", len(parts), wrapped)
	}
	if strings.ReplaceAll(wrapped, "\n", "") != longLine {
		t.Fatalf("wrapText lost characters: %q", wrapped)
	}

	// 2. Async repoLoadedMsg populates branch/commits and persists last_viewed_at when no Catch-Up triggers.
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	m := NewModel(Options{
		RepoRoot:   "/tmp/async-repo",
		Store:      st,
		Summarizer: &ai.MockClient{},
		ModelName:  "mock-ai",
		Limit:      20,
	})
	updated, cmd := m.Update(repoLoadedMsg{
		repoIdx:   0,
		branch:    "main",
		commits:   []git.Commit{{Hash: "aaa111", ShortHash: "aaa111", Author: "Alice", Date: now, Subject: "feat: async"}},
		showToast: true,
	})
	m = updated.(Model)
	if m.activeRepo().Branch != "main" || len(m.activeRepo().Commits) != 1 || !m.activeRepo().Initialized {
		t.Fatalf("expected async repoLoadedMsg to populate state, branch=%q commits=%d init=%v",
			m.activeRepo().Branch, len(m.activeRepo().Commits), m.activeRepo().Initialized)
	}
	if cmd == nil {
		t.Fatal("expected saveLastViewedCmd to be returned after initial load")
	}
	// Execute batch/cmd to persist LastViewedAt in memory store.
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				c()
			}
		}
	}
	if st.LastViewedAt().IsZero() {
		t.Fatal("expected LastViewedAt to be persisted on startup when no catchup is shown")
	}
}

func TestP1CatchUpWaitRefreshAllExportAndDiffWrap(t *testing.T) {
	now := time.Now()
	prev := now.Add(-30 * time.Minute)
	outPath := filepath.Join(t.TempDir(), "all-export.md")

	m := NewModel(Options{
		Repos: []RepoTarget{
			{Name: "server", Root: "/tmp/server", IsPrimary: true},
			{Name: "proto", Root: "/tmp/proto", IsPrimary: false},
		},
		PrevLastViewed: prev,
		OutputFile:     outPath,
		Summarizer:     &ai.MockClient{},
		ModelName:      "mock-ai",
		Limit:          20,
	})
	m.repos[0].Commits = []git.Commit{{Hash: "s1", ShortHash: "s1", Author: "Alice", Date: now.Add(-5 * time.Minute), Subject: "feat: server"}}
	m.repos[0].Pending["s1"] = true
	m.repos[0].Initialized = true
	m.repos[1].Commits = []git.Commit{{Hash: "p1", ShortHash: "p1", Author: "Bob", Date: now.Add(-1 * time.Minute), Subject: "feat: proto"}}
	m.repos[1].Records["p1"] = store.Record{CommitHash: "p1", ShortHash: "p1", ChangeType: "feat", RiskLevel: "high", Brief: "更新协议"}
	m.repos[1].Initialized = true

	// 1. Smart Catch-Up should wait while s1 is still Pending.
	cmd := m.maybeAutoTriggerCatchUp()
	if !m.autoCatchUpWaiting || m.catchUpMode || cmd == nil {
		t.Fatalf("expected autoCatchUpWaiting=true while pending, waiting=%v mode=%v", m.autoCatchUpWaiting, m.catchUpMode)
	}

	// Once worker finishes s1, Catch-Up opens automatically with the fresh AI summary.
	updated, cmd := m.Update(workerResultMsg{
		RepoRoot:   "/tmp/server",
		CommitHash: "s1",
		Record:     store.Record{CommitHash: "s1", ShortHash: "s1", ChangeType: "feat", RiskLevel: "low", Brief: "新增服务端接口"},
	})
	m = updated.(Model)
	if m.autoCatchUpWaiting || !m.catchUpMode || cmd == nil {
		t.Fatalf("expected Catch-Up to launch once pending finishes, waiting=%v mode=%v", m.autoCatchUpWaiting, m.catchUpMode)
	}
	// Finish Catch-Up loading and test 'r' refresh inside Catch-Up modal.
	updated, _ = m.Update(catchUpResultMsg{content: "简报 v1"})
	m = updated.(Model)
	updated, refreshCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	m = updated.(Model)
	if !m.catchUpLoading || refreshCmd == nil {
		t.Fatalf("expected 'r' inside Catch-Up modal to trigger regeneration")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)

	// 2. Switch to 0 All and press 'e' -> exports merged timeline with both repos.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("0")})
	m = updated.(Model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	m = updated.(Model)
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("expected merged export file at %s: %v", outPath, err)
	}
	if !strings.Contains(string(data), "`proto`") || !strings.Contains(string(data), "新增服务端接口") {
		t.Fatalf("unexpected 0 All export content:\n%s", string(data))
	}

	// 3. Fullscreen detail view 'w' toggles Diff soft wrap.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	if !m.detailWrap {
		t.Fatal("expected detailWrap=true by default")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("w")})
	m = updated.(Model)
	if m.detailWrap || !strings.Contains(m.View(), "换行:关") {
		t.Fatalf("expected 'w' to toggle detailWrap off, wrap=%v", m.detailWrap)
	}
}

func TestDetailAskCustomPromptMultiTurnAndHistory(t *testing.T) {
	origCopy := copyToClipboard
	defer func() { copyToClipboard = origCopy }()
	var copied string
	copyToClipboard = func(text string) error {
		copied = text
		return nil
	}

	now := time.Now()
	m := NewModel(Options{
		RepoRoot:   "/tmp/demo",
		Summarizer: &ai.MockClient{},
		ModelName:  "mock-ai",
		Language:   "zh-CN",
		Limit:      20,
	})
	m.repos[0].Commits = []git.Commit{
		{Hash: "1111111aaaa", ShortHash: "1111111", Author: "Alice", Date: now, Subject: "feat: add auth middleware"},
	}
	m.repos[0].Records["1111111aaaa"] = store.Record{
		CommitHash: "1111111aaaa",
		ShortHash:  "1111111",
		ChangeType: "feat",
		RiskLevel:  "high",
		Brief:      "新增 JWT 鉴权中间件",
		Model:      "mock-ai",
	}

	// Open fullscreen detail view and load diff.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	updated, _ = m.Update(fullDiffLoadedMsg{
		repoRoot: "/tmp/demo",
		hash:     "1111111aaaa",
		diff: git.CommitDiff{
			Stat: "auth.go | 20 ++++++++++++++++++++",
			Diff: "diff --git a/auth.go b/auth.go\n+func CheckJWT() {}",
		},
	})
	m = updated.(Model)

	// Press 'a' -> enters Ask AI input bar.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m = updated.(Model)
	if !m.detailAsking {
		t.Fatal("expected detailAsking=true after pressing 'a' in detail view")
	}
	if !strings.Contains(m.View(), "Ask AI >") {
		t.Fatalf("expected Ask AI prompt bar in detail view:\n%s", m.View())
	}

	// Typing '?' inside Ask AI input must NOT open help modal.
	for _, r := range "有没有并发风险?" {
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = updated.(Model)
	}
	if m.helpMode {
		t.Fatal("typing '?' inside Ask AI input should not open help modal")
	}
	if m.askInput.Value() != "有没有并发风险?" {
		t.Fatalf("unexpected askInput value: %q", m.askInput.Value())
	}

	// Press Enter -> sends async askCommitCmd and shows live thinking indicator.
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	if m.detailAsking || !m.detailAskLoading || cmd == nil {
		t.Fatalf("expected detailAsking=false, detailAskLoading=true, cmd!=nil; got asking=%v loading=%v", m.detailAsking, m.detailAskLoading)
	}
	if !strings.Contains(m.View(), "AI 正在思考") {
		t.Fatalf("expected thinking banner while waiting for AI:\n%s", m.View())
	}

	// Execute async command and deliver askCommitResultMsg.
	msg := cmd()
	updated, _ = m.Update(msg)
	m = updated.(Model)
	if m.detailAskLoading {
		t.Fatal("expected detailAskLoading=false after askCommitResultMsg")
	}
	view := m.View()
	if !strings.Contains(view, "AI 追问问答 (1):") || !strings.Contains(view, "有没有并发风险?") || !strings.Contains(view, "[Mock 回答 1111111]") {
		t.Fatalf("expected Q1/A1 rendered in detail view:\n%s", view)
	}

	// Press 'a' again, press Up to recall previous question from history, then Esc cancels without exiting detail view.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m = updated.(Model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = updated.(Model)
	if m.askInput.Value() != "有没有并发风险?" {
		t.Fatalf("expected Up arrow to recall prompt history, got %q", m.askInput.Value())
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.detailAsking || !m.detailMode {
		t.Fatalf("expected Esc in Ask input to close input bar while keeping detailMode=true; asking=%v detail=%v", m.detailAsking, m.detailMode)
	}

	// Ask a second follow-up question to verify multi-turn context propagation.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m = updated.(Model)
	for _, r := range "怎么补单测" {
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = updated.(Model)
	}
	updated, cmd2 := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	updated, _ = m.Update(cmd2())
	m = updated.(Model)
	content := m.buildFullDetailContent()
	if !strings.Contains(content, "AI 追问问答 (2):") || !strings.Contains(content, "已附带前 1 轮上下文") {
		t.Fatalf("expected multi-turn Q&A with prior history context:\n%s", content)
	}

	// Press 'Y' to copy the latest Q&A answer.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Y")})
	m = updated.(Model)
	if !strings.Contains(copied, "Q: 怎么补单测") || !strings.Contains(copied, "A (mock-ai):") {
		t.Fatalf("unexpected copied Q&A text: %q", copied)
	}
}
