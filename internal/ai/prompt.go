package ai

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/sung1011/gitpulse/internal/git"
)

// Summary is the structured AI output for a single commit.
type Summary struct {
	Type       string   `json:"type"`
	Risk       string   `json:"risk"`
	RiskReason string   `json:"risk_reason,omitempty"`
	Brief      string   `json:"brief"`
	Details    []string `json:"details"`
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
{
  "type": "<one of: feat, fix, refactor, perf, docs, test, chore, style, ci, build>",
  "risk": "<one of: low, medium, high>",
  "risk_reason": "<if risk is medium or high, a short phrase <= 20 chars in %s explaining why; otherwise empty string>",
  "brief": "<one concise sentence <= 40 chars in %s describing the core change>",
  "details": ["<key change 1 in %s>", "<key change 2 in %s>"]
}

Rules:
- Focus on WHAT changed and WHY, not just repeating filenames.
- Keep "brief" scannable in a single terminal table row.
- Include 1 to 4 concise bullet points in "details".
- Mark "risk" as "high" for breaking API/schema changes, auth/security changes, data migrations, payment/billing logic, or risky config changes.
- Mark "risk" as "medium" for non-trivial core logic refactors, concurrency changes, or dependency upgrades.
- Mark "risk" as "low" for routine features, minor fixes, docs, tests, or formatting.
- If the diff is truncated or empty, rely on the commit message and file stat summary.`,
		langDesc, langDesc, langDesc, langDesc,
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
				s.Type = NormalizeChangeType(s.Type)
				s.Risk = NormalizeRiskLevel(s.Risk)
				s.RiskReason = strings.TrimSpace(s.RiskReason)
				if s.Risk == "low" {
					s.RiskReason = ""
				}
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
		return Summary{Type: "chore", Risk: "low", Brief: "（无摘要）"}
	}
	details := []string(nil)
	if len(nonEmpty) > 1 {
		details = nonEmpty[1:]
	}
	return Summary{
		Type:    "chore",
		Risk:    "low",
		Brief:   nonEmpty[0],
		Details: details,
	}
}

// NormalizeChangeType maps arbitrary type strings into a known conventional commit category.
func NormalizeChangeType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "feat", "feature":
		return "feat"
	case "fix", "bugfix", "hotfix":
		return "fix"
	case "refactor":
		return "refactor"
	case "perf", "performance":
		return "perf"
	case "docs", "doc":
		return "docs"
	case "test", "tests":
		return "test"
	case "style":
		return "style"
	case "ci":
		return "ci"
	case "build":
		return "build"
	case "chore", "":
		return "chore"
	default:
		return "chore"
	}
}

// NormalizeRiskLevel normalizes risk level into low, medium, or high.
func NormalizeRiskLevel(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "high", "critical", "breaking":
		return "high"
	case "medium", "med", "moderate", "warn":
		return "medium"
	default:
		return "low"
	}
}

// InferChangeTypeFromSubject guesses a change type from a conventional commit subject prefix.
func InferChangeTypeFromSubject(subject string) string {
	lower := strings.ToLower(strings.TrimSpace(subject))
	for _, prefix := range []string{"feat", "fix", "refactor", "perf", "docs", "test", "style", "ci", "build", "chore"} {
		if strings.HasPrefix(lower, prefix+":") || strings.HasPrefix(lower, prefix+"(") {
			return prefix
		}
	}
	return "chore"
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
