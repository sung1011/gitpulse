package git

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// DefaultExcludes lists noisy files omitted from AI diff context by default.
var DefaultExcludes = []string{
	"*lock*",
	"package-lock.json",
	"yarn.lock",
	"pnpm-lock.yaml",
	"go.sum",
	"Cargo.lock",
	"poetry.lock",
	"*.min.js",
	"*.min.css",
	"dist/*",
	"build/*",
	"node_modules/*",
	"vendor/*",
}

// CommitDiff holds the filtered diff and stat summary for a commit.
type CommitDiff struct {
	Stat        string
	Diff        string
	Truncated   bool
	OriginalLen int
}

// GetCommitDiff extracts the file change stat and filtered/truncated patch for a commit.
func GetCommitDiff(repoRoot, hash string, maxDiffChars int, extraExcludes []string) (CommitDiff, error) {
	statOut, err := runGit(repoRoot, "show", "--stat", "--format=", hash)
	if err != nil {
		return CommitDiff{}, fmt.Errorf("git show --stat %s: %w", hash, err)
	}

	excludes := make([]string, 0, len(DefaultExcludes)+len(extraExcludes))
	excludes = append(excludes, DefaultExcludes...)
	excludes = append(excludes, extraExcludes...)

	diffArgs := []string{"show", "--format=", "--patch", "--no-color", hash, "--", "."}
	for _, pat := range excludes {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		diffArgs = append(diffArgs, fmt.Sprintf(":(exclude)%s", pat))
	}

	diffOut, err := runGit(repoRoot, diffArgs...)
	if err != nil {
		// Fall back to unfiltered stat-only if pathspec fails (e.g. empty root commit).
		diffOut = ""
	}

	truncated, didTruncate, origLen := TruncateUTF8(strings.TrimSpace(diffOut), maxDiffChars)

	return CommitDiff{
		Stat:        strings.TrimSpace(statOut),
		Diff:        truncated,
		Truncated:   didTruncate,
		OriginalLen: origLen,
	}, nil
}

// GetFullCommitDiff returns the full file change stat and patch (capped at maxChars for TUI safety).
func GetFullCommitDiff(repoRoot, hash string, maxChars int) (CommitDiff, error) {
	if maxChars <= 0 {
		maxChars = 200000
	}
	statOut, err := runGit(repoRoot, "show", "--stat", "--format=", hash)
	if err != nil {
		return CommitDiff{}, fmt.Errorf("git show --stat %s: %w", hash, err)
	}
	diffOut, err := runGit(repoRoot, "show", "--format=", "--patch", "--no-color", hash)
	if err != nil {
		return CommitDiff{}, fmt.Errorf("git show --patch %s: %w", hash, err)
	}
	truncated, didTruncate, origLen := TruncateUTF8(strings.TrimSpace(diffOut), maxChars)
	return CommitDiff{
		Stat:        strings.TrimSpace(statOut),
		Diff:        truncated,
		Truncated:   didTruncate,
		OriginalLen: origLen,
	}, nil
}

// TruncateUTF8 trims s to at most maxRunes runes on valid UTF-8 boundaries.
func TruncateUTF8(s string, maxRunes int) (result string, truncated bool, origRunes int) {
	origRunes = utf8.RuneCountInString(s)
	if maxRunes <= 0 || origRunes <= maxRunes {
		return s, false, origRunes
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx], true, origRunes
		}
		count++
	}
	return s, false, origRunes
}
