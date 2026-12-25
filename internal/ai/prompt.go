package ai

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/sung1011/gitpulse/internal/git"
)

// Summary is the structured AI output for a single commit.
type Summary struct {
	Brief   string   `json:"brief"`
	Details []string `json:"details"`
}

// SummarizeRequest bundles commit metadata and preprocessed diff for the LLM.
type SummarizeRequest struct {
	Commit   git.Commit
	Diff     git.CommitDiff
	Language string
}

// BuildSystemPrompt creates a concise instruction asking for structured JSON output.
func BuildSystemPrompt(language string) string {
	langDesc := "简体中文"
	if strings.HasPrefix(strings.ToLower(language), "en") {
		langDesc = "English"
	}
	return fmt.Sprintf(
		`You are a senior software engineer summarizing Git commits for a terminal dashboard.
Respond ONLY with a valid JSON object matching this exact schema (no markdown code fences, no extra prose):
{"brief": "<one concise sentence <= 40 chars in %s describing the core change>", "details": ["<key change 1 in %s>", "<key change 2 in %s>"]}

Rules:
- Focus on WHAT changed and WHY, not just repeating filenames.
- Keep "brief" scannable in a single terminal table row.
- Include 1 to 4 concise bullet points in "details".
- If the diff is truncated or empty, rely on the commit message and file stat summary.`,
		langDesc, langDesc, langDesc,
	)
}

// BuildUserPrompt formats the commit message, file stats, and filtered diff.
func BuildUserPrompt(req SummarizeRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Commit: %s\n", req.Commit.ShortHash)
	fmt.Fprintf(&b, "Author: %s\n", req.Commit.Author)
	fmt.Fprintf(&b, "Message:\n%s\n\n", req.Commit.RawMessage())

	if req.Diff.Stat != "" {
		fmt.Fprintf(&b, "Changed Files (--stat):\n%s\n\n", req.Diff.Stat)
	}

	if req.Diff.Diff != "" {
		fmt.Fprintf(&b, "Diff:\n%s\n", req.Diff.Diff)
		if req.Diff.Truncated {
			fmt.Fprintf(&b, "\n[Diff truncated at %d characters out of %d; rely on the file stat above for full scope.]\n",
				len([]rune(req.Diff.Diff)), req.Diff.OriginalLen)
		}
	} else {
		b.WriteString("Diff: (no text diff or only excluded files changed)\n")
	}

	return b.String()
}

// ParseSummary extracts a Summary from raw LLM text, tolerating markdown fences or plain text.
func ParseSummary(raw string) Summary {
	cleaned := strings.TrimSpace(raw)

	// Strip optional ```json ... ``` wrapper.
	if strings.HasPrefix(cleaned, "```") {
		lines := strings.Split(cleaned, "\n")
		if len(lines) >= 2 {
			lines = lines[1:]
			if strings.TrimSpace(lines[len(lines)-1]) == "```" {
				lines = lines[:len(lines)-1]
			}
			cleaned = strings.TrimSpace(strings.Join(lines, "\n"))
		}
	}

	// Attempt to locate JSON object if surrounded by extra text.
	if start := strings.Index(cleaned, "{"); start >= 0 {
		if end := strings.LastIndex(cleaned, "}"); end > start {
			candidate := cleaned[start : end+1]
			var s Summary
			if err := json.Unmarshal([]byte(candidate), &s); err == nil && strings.TrimSpace(s.Brief) != "" {
				s.Brief = strings.TrimSpace(s.Brief)
				s.Details = cleanBullets(s.Details)
				return s
			}
		}
	}

	// Fallback: treat first non-empty line as brief and remaining lines as details.
	lines := strings.Split(cleaned, "\n")
	var nonEmpty []string
	for _, l := range lines {
		l = strings.TrimSpace(strings.TrimLeft(l, "-*• "))
		if l != "" {
			nonEmpty = append(nonEmpty, l)
		}
	}
	if len(nonEmpty) == 0 {
		return Summary{Brief: "（无摘要）"}
	}
	details := []string(nil)
	if len(nonEmpty) > 1 {
		details = nonEmpty[1:]
	}
	return Summary{
		Brief:   nonEmpty[0],
		Details: details,
	}
}

func cleanBullets(in []string) []string {
	out := make([]string, 0, len(in))
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}
