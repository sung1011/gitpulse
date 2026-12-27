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

func TestJSONStorePruneAndExport(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "gitpulse.json")

	st, err := Open(storePath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	now := time.Now().Truncate(time.Second)
	rec1 := Record{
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
	recOld := Record{
		RepoPath:    "/tmp/demo",
		CommitHash:  "2222222222222222222222222222222222222222",
		ShortHash:   "2222222",
		Author:      "Bob",
		CommittedAt: now.Add(-time.Hour),
		RawMessage:  "chore: old commit",
		ChangeType:  "chore",
		RiskLevel:   "low",
		Brief:       "旧提交应被裁剪",
		Model:       "gemini-2.5-flash",
		CreatedAt:   now,
	}

	if err := st.Upsert(rec1); err != nil {
		t.Fatalf("Upsert rec1 failed: %v", err)
	}
	if err := st.Upsert(recOld); err != nil {
		t.Fatalf("Upsert recOld failed: %v", err)
	}

	// Prune to keep only rec1 (current list) and persist LastViewedAt.
	if err := st.PruneRepo("/tmp/demo", []string{rec1.CommitHash}); err != nil {
		t.Fatalf("PruneRepo failed: %v", err)
	}
	if err := st.SetLastViewedAt(now); err != nil {
		t.Fatalf("SetLastViewedAt failed: %v", err)
	}

	// Re-open from disk to verify persistence, pruning, and LastViewedAt.
	st2, err := Open(storePath)
	if err != nil {
		t.Fatalf("Re-open failed: %v", err)
	}
	if !st2.LastViewedAt().Equal(now) {
		t.Fatalf("expected LastViewedAt=%v, got %v", now, st2.LastViewedAt())
	}
	got, err := st2.GetMany("/tmp/demo", []string{rec1.CommitHash, recOld.CommitHash})
	if err != nil {
		t.Fatalf("GetMany failed: %v", err)
	}
	if len(got) != 1 || got[rec1.CommitHash].Brief != "新增用户登录功能" || got[rec1.CommitHash].ChangeType != "feat" || got[rec1.CommitHash].RiskLevel != "high" {
		t.Fatalf("unexpected cached records after prune: %+v", got)
	}

	commits := []git.Commit{
		{
			Hash:      rec1.CommitHash,
			ShortHash: rec1.ShortHash,
			Author:    rec1.Author,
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

func TestExportMergedCommits(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Truncate(time.Second)

	items := []MergedExportItem{
		{
			RepoName:  "proto",
			Commit:    git.Commit{Hash: "aaaa", ShortHash: "aaaa", Author: "Carol", Date: now, Subject: "feat: proto"},
			Record:    Record{ChangeType: "feat", RiskLevel: "high", Brief: "修改协议结构", Model: "gemini-2.5-flash"},
			HasRecord: true,
		},
		{
			RepoName:  "server",
			Commit:    git.Commit{Hash: "bbbb", ShortHash: "bbbb", Author: "Alice", Date: now.Add(-time.Minute), Subject: "fix: api"},
			Record:    Record{ChangeType: "fix", RiskLevel: "low", Brief: "修复超时逻辑", Model: "gemini-2.5-flash"},
			HasRecord: true,
		},
	}

	mdPath := filepath.Join(dir, "all.md")
	if err := ExportMergedCommits(mdPath, []string{"server", "proto"}, items); err != nil {
		t.Fatalf("ExportMergedCommits md failed: %v", err)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	mdStr := string(mdBytes)
	if !strings.Contains(mdStr, "| Repo |") || !strings.Contains(mdStr, "`proto`") || !strings.Contains(mdStr, "修改协议结构") {
		t.Fatalf("unexpected merged markdown:\n%s", mdStr)
	}

	jsonPath := filepath.Join(dir, "all.json")
	if err := ExportMergedCommits(jsonPath, []string{"server", "proto"}, items); err != nil {
		t.Fatalf("ExportMergedCommits json failed: %v", err)
	}
	jsonBytes, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var payload ExportPayload
	if err := json.Unmarshal(jsonBytes, &payload); err != nil {
		t.Fatalf("invalid merged json: %v", err)
	}
	if payload.Count != 2 || payload.Commits[0].Repo != "proto" || payload.Commits[1].Repo != "server" {
		t.Fatalf("unexpected merged json payload: %+v", payload)
	}
}
