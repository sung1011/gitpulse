package git

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFetchCheckRemoteAndPull(t *testing.T) {
	base := t.TempDir()
	originDir := filepath.Join(base, "origin.git")
	dev1 := filepath.Join(base, "dev1")
	dev2 := filepath.Join(base, "dev2")

	mustRun(t, base, "git", "init", "--bare", originDir)
	mustRun(t, base, "git", "clone", originDir, dev1)
	mustRun(t, dev1, "git", "config", "user.name", "Dev1")
	mustRun(t, dev1, "git", "config", "user.email", "dev1@example.com")
	mustRun(t, dev1, "git", "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(dev1, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, dev1, "git", "add", ".")
	mustRun(t, dev1, "git", "commit", "-m", "feat: v1")
	mustRun(t, dev1, "git", "push", "-u", "origin", "main")

	// Second clone pushes a new commit to origin.
	mustRun(t, base, "git", "clone", "-b", "main", originDir, dev2)
	mustRun(t, dev2, "git", "config", "user.name", "Dev2")
	mustRun(t, dev2, "git", "config", "user.email", "dev2@example.com")
	if err := os.WriteFile(filepath.Join(dev2, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, dev2, "git", "add", ".")
	mustRun(t, dev2, "git", "commit", "-m", "feat: v2 from remote")
	mustRun(t, dev2, "git", "push", "origin", "main")

	// dev1 should detect 1 commit behind origin/main.
	st, err := FetchAndCheckRemote(dev1)
	if err != nil {
		t.Fatalf("FetchAndCheckRemote failed: %v", err)
	}
	if st.Upstream != "origin/main" || st.Behind != 1 || st.Ahead != 0 {
		t.Fatalf("expected behind=1 on origin/main, got %+v", st)
	}

	// Pulling in dev1 should fast-forward and bring behind back to 0.
	if _, err := Pull(dev1); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	st2, err := CheckRemoteCounts(dev1, st.Upstream)
	if err != nil {
		t.Fatalf("CheckRemoteCounts failed: %v", err)
	}
	if st2.Behind != 0 {
		t.Fatalf("expected behind=0 after pull, got %+v", st2)
	}
}
