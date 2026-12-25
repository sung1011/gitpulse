package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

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
	m.commits = []git.Commit{
		{Hash: "1111111111111111", ShortHash: "1111111", Author: "Alice", Date: now, Subject: "feat: login"},
		{Hash: "2222222222222222", ShortHash: "2222222", Author: "Bob", Date: now.Add(-time.Hour), Subject: "fix: payment timeout"},
		{Hash: "3333333333333333", ShortHash: "3333333", Author: "Alice", Date: now.Add(-2 * time.Hour), Subject: "docs: update readme"},
	}
	m.records["1111111111111111"] = store.Record{
		CommitHash: "1111111111111111",
		ShortHash:  "1111111",
		ChangeType: "feat",
		RiskLevel:  "high",
		RiskReason: "修改鉴权逻辑",
		Brief:      "新增 JWT 鉴权登录接口",
		Details:    []string{"校验令牌有效期", "补充登录单元测试"},
		Model:      "gemini-2.5-flash",
	}
	m.records["2222222222222222"] = store.Record{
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
		hash: "1111111111111111",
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
	if !strings.Contains(view, "Commit 详情 · 1111111") || !strings.Contains(view, "auth.go") || !strings.Contains(view, "Verify") {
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
	if len(m.records) != 2 {
		t.Fatalf("expected 2 cached records initially, got %d", len(m.records))
	}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("R")})
	m = updated.(Model)
	if len(m.records) != 0 {
		t.Fatalf("expected all cached records cleared on R, got %d", len(m.records))
	}
}
