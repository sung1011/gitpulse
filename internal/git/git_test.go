package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTruncateUTF8(t *testing.T) {
	s := "你好世界Hello"
	got, truncated, orig := TruncateUTF8(s, 4)
	if !truncated || orig != 9 || got != "你好世界" {
		t.Fatalf("unexpected truncate result: got=%q truncated=%v orig=%d", got, truncated, orig)
	}

	got2, truncated2, orig2 := TruncateUTF8(s, 20)
	if truncated2 || orig2 != 9 || got2 != s {
		t.Fatalf("expected no truncation: got=%q truncated=%v orig=%d", got2, truncated2, orig2)
	}
}

func TestRecentCommitsAndDiffAndWatcher(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "git", "init", "-b", "main")
	mustRun(t, dir, "git", "config", "user.name", "Tester")
	mustRun(t, dir, "git", "config", "user.email", "tester@example.com")

	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(`{"lock":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, dir, "git", "add", ".")
	mustRun(t, dir, "git", "commit", "-m", "feat: initial commit")

	commits, err := RecentCommits(dir, 20, false)
	if err != nil {
		t.Fatalf("RecentCommits failed: %v", err)
	}
	if len(commits) != 1 {
		t.Fatalf("expected 1 commit, got %d", len(commits))
	}
	if commits[0].Subject != "feat: initial commit" {
		t.Fatalf("unexpected subject: %q", commits[0].Subject)
	}

	diff, err := GetCommitDiff(dir, commits[0].Hash, 1000, nil)
	if err != nil {
		t.Fatalf("GetCommitDiff failed: %v", err)
	}
	if !strings.Contains(diff.Diff, "main.go") {
		t.Fatalf("expected main.go in diff, got: %s", diff.Diff)
	}
	if strings.Contains(diff.Diff, "package-lock.json") {
		t.Fatalf("expected package-lock.json to be excluded from diff, got: %s", diff.Diff)
	}

	// Verify watcher triggers on a new commit.
	gitDir, err := ResolveGitDir(dir)
	if err != nil {
		t.Fatalf("ResolveGitDir failed: %v", err)
	}
	w, err := NewWatcher(gitDir, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	defer w.Close()

	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, dir, "git", "add", "main.go")
	mustRun(t, dir, "git", "commit", "-m", "feat: add println")

	select {
	case <-w.Events():
		// Expected!
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for git watcher event after commit")
	}

	// Verify watcher also catches nested branch names like feat/nested/sub.
	mustRun(t, dir, "git", "checkout", "-b", "feat/nested/sub")
	select {
	case <-w.Events():
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for git watcher event after nested branch checkout")
	}

	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() { println(2) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, dir, "git", "add", "main.go")
	mustRun(t, dir, "git", "commit", "-m", "feat: commit on nested branch")

	select {
	case <-w.Events():
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for git watcher event after commit on nested branch")
	}
}

func mustRun(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, string(out))
	}
}
