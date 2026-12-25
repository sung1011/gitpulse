package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sung1011/gitpulse/internal/git"
)

func TestSQLiteAndExport(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "gitpulse.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	now := time.Now().Truncate(time.Second)
	rec := Record{
		RepoPath:    "/tmp/demo",
		CommitHash:  "1111111111111111111111111111111111111111",
		ShortHash:   "1111111",
		Author:      "Alice",
		CommittedAt: now,
		RawMessage:  "feat: add login",
		ChangeType:  "feat",
		RiskLevel:   "high",
		RiskReason:  "新增鉴权入口",
		Brief:       "新增用户登录功能",
		Details:     []string{"实现登录接口", "添加会话校验"},
		FilesStat:   "auth.go | 42 +++",
		Model:       "gemini-2.5-flash",
		CreatedAt:   now,
	}

	if err := st.Upsert(rec); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}

	got, err := st.GetMany("/tmp/demo", []string{rec.CommitHash})
	if err != nil {
		t.Fatalf("GetMany failed: %v", err)
	}
	if len(got) != 1 || got[rec.CommitHash].Brief != "新增用户登录功能" || got[rec.CommitHash].ChangeType != "feat" || got[rec.CommitHash].RiskLevel != "high" {
		t.Fatalf("unexpected cached record: %+v", got)
	}

	commits := []git.Commit{
		{
			Hash:      rec.CommitHash,
			ShortHash: rec.ShortHash,
			Author:    rec.Author,
			Date:      now,
			Subject:   "feat: add login",
		},
	}

	mdPath := filepath.Join(dir, "out.md")
	if err := ExportCommits(mdPath, "/tmp/demo", "main", commits, got); err != nil {
		t.Fatalf("ExportCommits markdown failed: %v", err)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mdBytes), "新增用户登录功能") {
		t.Fatalf("markdown export missing brief: %s", string(mdBytes))
	}

	jsonPath := filepath.Join(dir, "out.json")
	if err := ExportCommits(jsonPath, "/tmp/demo", "main", commits, got); err != nil {
		t.Fatalf("ExportCommits json failed: %v", err)
	}
	jsonBytes, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var payload ExportPayload
	if err := json.Unmarshal(jsonBytes, &payload); err != nil {
		t.Fatalf("invalid json export: %v", err)
	}
	if payload.Count != 1 || payload.Commits[0].Brief != "新增用户登录功能" {
		t.Fatalf("unexpected json payload: %+v", payload)
	}
}
