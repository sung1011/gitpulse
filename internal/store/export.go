package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sung1011/gitpulse/internal/git"
)

// ExportEntry represents a single commit in JSON exports.
type ExportEntry struct {
	Repo        string   `json:"repo,omitempty"`
	Hash        string   `json:"hash"`
	ShortHash   string   `json:"short_hash"`
	Author      string   `json:"author"`
	CommittedAt string   `json:"committed_at"`
	RawMessage  string   `json:"raw_message"`
	ChangeType  string   `json:"change_type,omitempty"`
	RiskLevel   string   `json:"risk_level,omitempty"`
	RiskReason  string   `json:"risk_reason,omitempty"`
	Brief       string   `json:"brief"`
	Details     []string `json:"details,omitempty"`
	FilesStat   string   `json:"files_stat,omitempty"`
	Model       string   `json:"model,omitempty"`
}

// ExportPayload is the top-level JSON export structure.
type ExportPayload struct {
	Repository string        `json:"repository"`
	Branch     string        `json:"branch"`
	ExportedAt string        `json:"exported_at"`
	Count      int           `json:"count"`
	Commits    []ExportEntry `json:"commits"`
}

// MergedExportItem represents a commit belonging to a named repository for cross-repo ("0 All") export.
type MergedExportItem struct {
	RepoName  string
	Commit    git.Commit
	Record    Record
	HasRecord bool
}

// ExportCommits persists a single repository's commits and AI summaries atomically to Markdown or JSON.
func ExportCommits(outPath, repoPath, branch string, commits []git.Commit, records map[string]Record) error {
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("output path is empty")
	}

	var data []byte
	var err error
	if strings.EqualFold(filepath.Ext(outPath), ".json") {
		data, err = renderJSON(repoPath, branch, commits, records)
	} else {
		data = []byte(renderMarkdown(repoPath, branch, commits, records))
	}
	if err != nil {
		return err
	}

	return writeFileAtomic(outPath, data)
}

// ExportMergedCommits persists the cross-repo ("0 All") merged timeline atomically to Markdown or JSON.
func ExportMergedCommits(outPath string, repoNames []string, items []MergedExportItem) error {
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("output path is empty")
	}

	var data []byte
	var err error
	if strings.EqualFold(filepath.Ext(outPath), ".json") {
		data, err = renderMergedJSON(repoNames, items)
	} else {
		data = []byte(renderMergedMarkdown(repoNames, items))
	}
	if err != nil {
		return err
	}

	return writeFileAtomic(outPath, data)
}

func writeFileAtomic(outPath string, data []byte) error {
	dir := filepath.Dir(outPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create output dir: %w", err)
		}
	}

	tmp, err := os.CreateTemp(dir, ".gitpulse-export-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func buildExportEntry(repoName string, c git.Commit, rec Record, hasRec bool) ExportEntry {
	entry := ExportEntry{
		Repo:        repoName,
		Hash:        c.Hash,
		ShortHash:   c.ShortHash,
		Author:      c.Author,
		CommittedAt: c.Date.Format(time.RFC3339),
		RawMessage:  c.RawMessage(),
	}
	if hasRec {
		entry.ChangeType = rec.ChangeType
		entry.RiskLevel = rec.RiskLevel
		entry.RiskReason = rec.RiskReason
		entry.Brief = rec.Brief
		entry.Details = rec.Details
		entry.FilesStat = rec.FilesStat
		entry.Model = rec.Model
	}
	return entry
}

func renderJSON(repoPath, branch string, commits []git.Commit, records map[string]Record) ([]byte, error) {
	entries := make([]ExportEntry, 0, len(commits))
	for _, c := range commits {
		rec, ok := records[c.Hash]
		entries = append(entries, buildExportEntry("", c, rec, ok))
	}
	payload := ExportPayload{
		Repository: repoPath,
		Branch:     branch,
		ExportedAt: time.Now().Format(time.RFC3339),
		Count:      len(entries),
		Commits:    entries,
	}
	return json.MarshalIndent(payload, "", "  ")
}

func renderMergedJSON(repoNames []string, items []MergedExportItem) ([]byte, error) {
	entries := make([]ExportEntry, 0, len(items))
	for _, it := range items {
		entries = append(entries, buildExportEntry(it.RepoName, it.Commit, it.Record, it.HasRecord))
	}
	payload := ExportPayload{
		Repository: "All (" + strings.Join(repoNames, ", ") + ")",
		Branch:     "multi-repo",
		ExportedAt: time.Now().Format(time.RFC3339),
		Count:      len(entries),
		Commits:    entries,
	}
	return json.MarshalIndent(payload, "", "  ")
}

func formatRiskMarkdown(risk string) string {
	switch risk {
	case "high":
		return "⚠️ HIGH"
	case "medium":
		return "⚡ MED"
	case "low":
		return "low"
	default:
		return "-"
	}
}

func renderMarkdown(repoPath, branch string, commits []git.Commit, records map[string]Record) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# GitPulse Summary — %s (%s)\n\n", filepath.Base(repoPath), branch)
	fmt.Fprintf(&b, "- **Repository**: `%s`\n", repoPath)
	fmt.Fprintf(&b, "- **Updated**: %s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "- **Commits**: %d\n\n", len(commits))

	b.WriteString("| Time | Hash | Type | Risk | Author | AI Summary |\n")
	b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- |\n")
	for _, c := range commits {
		brief := "_(pending)_"
		cType := "-"
		risk := "-"
		if rec, ok := records[c.Hash]; ok && rec.Brief != "" {
			brief = escapeMarkdownCell(rec.Brief)
			if rec.ChangeType != "" {
				cType = "`" + rec.ChangeType + "`"
			}
			risk = formatRiskMarkdown(rec.RiskLevel)
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s | %s | %s | %s |\n",
			c.Date.Format("2006-01-02 15:04"),
			c.ShortHash,
			cType,
			risk,
			escapeMarkdownCell(c.Author),
			brief,
		)
	}

	b.WriteString("\n---\n\n## Details\n\n")
	for _, c := range commits {
		rec, hasRec := records[c.Hash]
		appendMarkdownDetail(&b, "", c, rec, hasRec)
	}

	return b.String()
}

func renderMergedMarkdown(repoNames []string, items []MergedExportItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# GitPulse All-Repo Timeline (%d repos)\n\n", len(repoNames))
	fmt.Fprintf(&b, "- **Repositories**: %s\n", strings.Join(repoNames, ", "))
	fmt.Fprintf(&b, "- **Updated**: %s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "- **Commits**: %d\n\n", len(items))

	b.WriteString("| Time | Repo | Hash | Type | Risk | Author | AI Summary |\n")
	b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- | :--- |\n")
	for _, it := range items {
		brief := "_(pending)_"
		cType := "-"
		risk := "-"
		if it.HasRecord && it.Record.Brief != "" {
			brief = escapeMarkdownCell(it.Record.Brief)
			if it.Record.ChangeType != "" {
				cType = "`" + it.Record.ChangeType + "`"
			}
			risk = formatRiskMarkdown(it.Record.RiskLevel)
		}
		fmt.Fprintf(&b, "| %s | `%s` | `%s` | %s | %s | %s | %s |\n",
			it.Commit.Date.Format("2006-01-02 15:04"),
			escapeMarkdownCell(it.RepoName),
			it.Commit.ShortHash,
			cType,
			risk,
			escapeMarkdownCell(it.Commit.Author),
			brief,
		)
	}

	b.WriteString("\n---\n\n## Details\n\n")
	for _, it := range items {
		appendMarkdownDetail(&b, it.RepoName, it.Commit, it.Record, it.HasRecord)
	}

	return b.String()
}

func appendMarkdownDetail(b *strings.Builder, repoName string, c git.Commit, rec Record, hasRec bool) {
	if repoName != "" {
		fmt.Fprintf(b, "### `[%s]` `%s` %s\n\n", repoName, c.ShortHash, c.Subject)
	} else {
		fmt.Fprintf(b, "### `%s` %s\n\n", c.ShortHash, c.Subject)
	}
	fmt.Fprintf(b, "- **Author**: %s · **Date**: %s\n", c.Author, c.Date.Format("2006-01-02 15:04:05"))
	if hasRec {
		if rec.ChangeType != "" || rec.RiskLevel != "" {
			line := fmt.Sprintf("- **Type**: `%s` · **Risk**: `%s`", rec.ChangeType, rec.RiskLevel)
			if rec.RiskReason != "" {
				line += " (" + rec.RiskReason + ")"
			}
			b.WriteString(line + "\n")
		}
		if rec.Brief != "" {
			fmt.Fprintf(b, "- **AI Brief** (`%s`): %s\n", rec.Model, rec.Brief)
		}
		for _, d := range rec.Details {
			fmt.Fprintf(b, "  - %s\n", d)
		}
		if rec.FilesStat != "" {
			fmt.Fprintf(b, "\n```text\n%s\n```\n", rec.FilesStat)
		}
	}
	b.WriteString("\n")
}

func escapeMarkdownCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
