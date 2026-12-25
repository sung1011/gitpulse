package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// RemoteStatus represents how far the current branch is ahead/behind its upstream.
type RemoteStatus struct {
	Upstream string
	Ahead    int
	Behind   int
}

// FetchAndCheckRemote runs a non-interactive `git fetch --quiet` and checks ahead/behind counts.
// If the current branch has no upstream configured, it returns an empty RemoteStatus without error.
func FetchAndCheckRemote(repoRoot string) (RemoteStatus, error) {
	upstream, err := runGitWithTimeout(repoRoot, 5*time.Second, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
	if err != nil {
		// No upstream tracking branch configured (e.g. local-only branch or detached HEAD).
		return RemoteStatus{}, nil
	}
	upstream = strings.TrimSpace(upstream)

	if _, err := runGitWithTimeout(repoRoot, 20*time.Second, "fetch", "--quiet"); err != nil {
		return RemoteStatus{Upstream: upstream}, fmt.Errorf("git fetch: %w", err)
	}

	return CheckRemoteCounts(repoRoot, upstream)
}

// CheckRemoteCounts computes ahead/behind counts against the configured upstream without fetching.
func CheckRemoteCounts(repoRoot, upstream string) (RemoteStatus, error) {
	if upstream == "" {
		u, err := runGitWithTimeout(repoRoot, 5*time.Second, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
		if err != nil {
			return RemoteStatus{}, nil
		}
		upstream = strings.TrimSpace(u)
	}

	out, err := runGitWithTimeout(repoRoot, 5*time.Second, "rev-list", "--left-right", "--count", "HEAD...@{u}")
	if err != nil {
		return RemoteStatus{Upstream: upstream}, err
	}

	parts := strings.Fields(strings.TrimSpace(out))
	if len(parts) != 2 {
		return RemoteStatus{Upstream: upstream}, nil
	}
	ahead, _ := strconv.Atoi(parts[0])
	behind, _ := strconv.Atoi(parts[1])

	return RemoteStatus{
		Upstream: upstream,
		Ahead:    ahead,
		Behind:   behind,
	}, nil
}

// Pull runs `git pull` non-interactively in repoRoot.
func Pull(repoRoot string) (string, error) {
	out, err := runGitWithTimeout(repoRoot, 45*time.Second, "pull")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func runGitWithTimeout(dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	// Prevent git from hanging on interactive credential prompts in the background.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", errors.New("操作超时")
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}
