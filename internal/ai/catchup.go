package ai

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// CatchUpCommit represents a single commit entry fed into the cross-repo Catch-Up briefing.
type CatchUpCommit struct {
	RepoName   string
	ShortHash  string
	Author     string
	Date       time.Time
	Subject    string
	ChangeType string
	RiskLevel  string
	RiskReason string
	Brief      string
}

// CatchUpRequest holds the commits and metadata for generating a Catch-Up briefing.
type CatchUpRequest struct {
	Since    time.Time
	Commits  []CatchUpCommit
	Language string
}

// BuildCatchUpSystemPrompt instructs the LLM to produce a crisp 30-second grouped briefing.
func BuildCatchUpSystemPrompt(language string) string {
	langDesc := "简体中文"
	if strings.HasPrefix(strings.ToLower(language), "en") {
		langDesc = "English"
	}
	return fmt.Sprintf(
		`You are a senior engineering lead writing a 30-second Catch-Up briefing across one or more Git repositories in %s.
Group the new commits into up to 3 clear sections (omit any empty section):
1. ⚠️ 高风险 / 重点关注 (breaking changes, auth/security, schema/proto, risky config)
2. ✨ 核心新功能 (new features and notable improvements)
3. 🐛 重要修复与维护 (bug fixes, refactors, docs/chores summarized briefly)

End with a 1-sentence "📌 全局一句话" takeaway.
Rules:
- Always prefix each bullet with the repository name like [server] or [proto].
- Merge related small commits into one concise bullet instead of listing every commit verbatim.
- Keep the entire briefing concise and scannable in a terminal window (no markdown tables).`,
		langDesc,
	)
}

// BuildCatchUpUserPrompt formats commits for the Catch-Up LLM prompt.
func BuildCatchUpUserPrompt(req CatchUpRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Time window: since %s (%d new commits)\n\n", req.Since.Format("2006-01-02 15:04"), len(req.Commits))
	for _, c := range req.Commits {
		summary := c.Brief
		if summary == "" {
			summary = c.Subject
		}
		meta := ""
		if c.ChangeType != "" {
			meta += "[" + c.ChangeType + "]"
		}
		if c.RiskLevel == "high" || c.RiskLevel == "medium" {
			meta += "[risk:" + c.RiskLevel
			if c.RiskReason != "" {
				meta += " " + c.RiskReason
			}
			meta += "]"
		}
		fmt.Fprintf(&b, "- [%s] %s %s (%s) %s %s\n",
			c.RepoName,
			c.Date.Format("01-02 15:04"),
			c.ShortHash,
			c.Author,
			meta,
			summary,
		)
	}
	return b.String()
}

// SummarizeCatchUp generates a cross-repo Catch-Up briefing using OpenAIClient.
func (c *OpenAIClient) SummarizeCatchUp(ctx context.Context, req CatchUpRequest) (string, error) {
	if len(req.Commits) == 0 {
		return "暂无新提交。", nil
	}
	return c.chatText(ctx, BuildCatchUpSystemPrompt(req.Language), BuildCatchUpUserPrompt(req))
}

// SummarizeCatchUp produces a deterministic offline Catch-Up briefing for --mock-ai mode.
func (m *MockClient) SummarizeCatchUp(ctx context.Context, req CatchUpRequest) (string, error) {
	if m.Delay > 0 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(m.Delay):
		}
	}
	if len(req.Commits) == 0 {
		return "暂无新提交。", nil
	}

	var high, feat, other []string
	for _, c := range req.Commits {
		text := c.Brief
		if text == "" {
			text = c.Subject
		}
		line := fmt.Sprintf("• [%s] %s (%s) — %s", c.RepoName, c.ShortHash, c.Author, text)
		switch {
		case c.RiskLevel == "high":
			high = append(high, line)
		case c.ChangeType == "feat":
			feat = append(feat, line)
		default:
			other = append(other, line)
		}
	}

	var b strings.Builder
	if len(high) > 0 {
		b.WriteString("⚠️ 高风险 / 重点关注\n")
		b.WriteString(strings.Join(high, "\n") + "\n\n")
	}
	if len(feat) > 0 {
		b.WriteString("✨ 核心新功能\n")
		b.WriteString(strings.Join(feat, "\n") + "\n\n")
	}
	if len(other) > 0 {
		b.WriteString("🐛 重要修复与维护\n")
		b.WriteString(strings.Join(other, "\n") + "\n\n")
	}
	fmt.Fprintf(&b, "📌 全局一句话\n自 %s 以来共汇总 %d 条新提交（高风险 %d 条，新功能 %d 条）。",
		req.Since.Format("01-02 15:04"), len(req.Commits), len(high), len(feat))
	return b.String(), nil
}
