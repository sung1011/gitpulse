package git

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Commit represents a single Git commit's metadata.
type Commit struct {
	Hash      string
	ShortHash string
	Author    string
	Date      time.Time
	Subject   string
	Body      string
}

// RawMessage returns the combined subject and body of the commit message.
func (c Commit) RawMessage() string {
	if strings.TrimSpace(c.Body) == "" {
		return c.Subject
	}
	return c.Subject + "\n\n" + strings.TrimSpace(c.Body)
}

// ResolveRepoRoot returns the top-level directory of the Git repository containing dir.
func ResolveRepoRoot(dir string) (string, error) {
	out, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not a git repository (%s): %w", dir, err)
	}
	return strings.TrimSpace(out), nil
}

// ResolveGitDir returns the absolute path to the .git directory (supports worktrees/submodules).
func ResolveGitDir(repoRoot string) (string, error) {
	out, err := runGit(repoRoot, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", fmt.Errorf("resolve git dir: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// CurrentBranch returns the current branch name or short HEAD hash when detached.
func CurrentBranch(repoRoot string) string {
	out, err := runGit(repoRoot, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "unknown"
	}
	branch := strings.TrimSpace(out)
	if branch == "HEAD" {
		if sha, err := runGit(repoRoot, "rev-parse", "--short", "HEAD"); err == nil {
			return "detached@" + strings.TrimSpace(sha)
		}
	}
	return branch
}

// RecentCommits fetches up to limit commits in reverse-chronological order (newest first).
func RecentCommits(repoRoot string, limit int, firstParent bool) ([]Commit, error) {
	if limit <= 0 {
		limit = 20
	}

	args := []string{
		"log",
		fmt.Sprintf("-n%d", limit),
		"--date=unix",
		"--format=%H%x1f%h%x1f%an%x1f%at%x1f%s%x1f%b%x1e",
	}
	if firstParent {
		args = append(args, "--first-parent")
	}

	out, err := runGit(repoRoot, args...)
	if err != nil {
		// Handle empty repository with no commits yet gracefully.
		if strings.Contains(err.Error(), "does not have any commits yet") ||
			strings.Contains(err.Error(), "bad default revision") {
			return nil, nil
		}
		return nil, err
	}

	return parseCommits(out), nil
}

func parseCommits(raw string) []Commit {
	records := strings.Split(raw, "\x1e")
	commits := make([]Commit, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, "\x1f")
		if len(fields) < 5 {
			continue
		}
		ts, _ := strconv.ParseInt(strings.TrimSpace(fields[3]), 10, 64)
		body := ""
		if len(fields) >= 6 {
			body = strings.TrimSpace(fields[5])
		}
		commits = append(commits, Commit{
			Hash:      strings.TrimSpace(fields[0]),
			ShortHash: strings.TrimSpace(fields[1]),
			Author:    strings.TrimSpace(fields[2]),
			Date:      time.Unix(ts, 0),
			Subject:   strings.TrimSpace(fields[4]),
			Body:      body,
		})
	}
	return commits
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}
