package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sung1011/gitpulse/internal/git"
)

const (
	defaultAskMaxDiffChars = 32000
	maxAskHistoryTurns     = 6
)

// AskCommitTurn represents one completed user question and assistant answer on a commit.
type AskCommitTurn struct {
	Question string
	Answer   string
}

// AskCommitRequest bundles commit context, optional prior Q&A history, and the user's custom prompt.
type AskCommitRequest struct {
	Commit       git.Commit
	Diff         git.CommitDiff
	Summary      *Summary
	History      []AskCommitTurn
	Question     string
	Language     string
	MaxDiffChars int
}

// BuildAskCommitSystemPrompt instructs the LLM to answer targeted questions grounded in the commit diff.
func BuildAskCommitSystemPrompt(language string) string {
	langDesc := "简体中文"
	if strings.HasPrefix(strings.ToLower(language), "en") {
		langDesc = "English"
	}
	return fmt.Sprintf(
		`You are a senior software engineer helping a developer inspect a specific Git commit inside a terminal tool.
Answer the user's question in %s based on the commit metadata, file stats, existing summary, and diff provided.

Rules:
- Be direct, concrete, and concise; reference specific file paths, functions, or diff hunks when relevant.
- If the answer cannot be fully verified from the diff alone (for example, callers in untouched files or truncated hunks), clearly state what is visible in the commit and what needs checking outside the diff.
- Format cleanly for a terminal viewport using short paragraphs or bullet points (avoid wide Markdown tables).`,
		langDesc,
	)
}

// BuildAskCommitContextPrompt builds the shared commit context block fed to the LLM.
func BuildAskCommitContextPrompt(req AskCommitRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Commit: %s (%s)\n", req.Commit.ShortHash, req.Commit.Hash)
	fmt.Fprintf(&b, "Author: %s <%s>\n", req.Commit.Author, req.Commit.Date.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "Message:\n%s\n", req.Commit.RawMessage())

	if req.Summary != nil && strings.TrimSpace(req.Summary.Brief) != "" {
		fmt.Fprintf(&b, "\nExisting AI Summary:\n- Brief: %s\n", req.Summary.Brief)
		if req.Summary.Type != "" || req.Summary.Risk != "" {
			fmt.Fprintf(&b, "- Type/Risk: %s / %s", req.Summary.Type, req.Summary.Risk)
			if req.Summary.RiskReason != "" {
				fmt.Fprintf(&b, " (%s)", req.Summary.RiskReason)
			}
			b.WriteString("\n")
		}
		for _, d := range req.Summary.Details {
			fmt.Fprintf(&b, "- %s\n", d)
		}
	}

	if req.Diff.Stat != "" {
		fmt.Fprintf(&b, "\nChanged Files (--stat):\n%s\n", req.Diff.Stat)
	}

	maxChars := req.MaxDiffChars
	if maxChars <= 0 {
		maxChars = defaultAskMaxDiffChars
	}
	if req.Diff.Diff != "" {
		diffText := req.Diff.Diff
		truncated := req.Diff.Truncated
		origLen := req.Diff.OriginalLen
		runes := []rune(diffText)
		if origLen < len(runes) {
			origLen = len(runes)
		}
		if len(runes) > maxChars {
			diffText = string(runes[:maxChars])
			truncated = true
		}
		fmt.Fprintf(&b, "\nDiff:\n%s\n", diffText)
		if truncated {
			fmt.Fprintf(&b, "\n[Diff truncated at %d characters out of %d; rely on the file stat above for full scope.]\n",
				len([]rune(diffText)), origLen)
		}
	} else {
		b.WriteString("\nDiff: (no text diff available)\n")
	}

	return b.String()
}

// buildAskCommitMessages builds a multi-turn OpenAI chat message list with commit context + Q&A history.
func buildAskCommitMessages(req AskCommitRequest) []chatMessage {
	msgs := []chatMessage{
		{Role: "system", Content: BuildAskCommitSystemPrompt(req.Language)},
	}

	ctxBlock := BuildAskCommitContextPrompt(req)
	history := req.History
	if len(history) > maxAskHistoryTurns {
		history = history[len(history)-maxAskHistoryTurns:]
	}

	question := strings.TrimSpace(req.Question)
	if len(history) == 0 {
		msgs = append(msgs, chatMessage{
			Role:    "user",
			Content: fmt.Sprintf("%s\n---\nUser Question:\n%s", ctxBlock, question),
		})
		return msgs
	}

	// Attach commit context to the opening turn, then replay prior turns cleanly.
	for i, turn := range history {
		q := strings.TrimSpace(turn.Question)
		a := strings.TrimSpace(turn.Answer)
		if q == "" {
			continue
		}
		if i == 0 {
			msgs = append(msgs, chatMessage{
				Role:    "user",
				Content: fmt.Sprintf("%s\n---\nUser Question:\n%s", ctxBlock, q),
			})
		} else {
			msgs = append(msgs, chatMessage{Role: "user", Content: q})
		}
		if a != "" {
			msgs = append(msgs, chatMessage{Role: "assistant", Content: a})
		}
	}
	msgs = append(msgs, chatMessage{Role: "user", Content: question})
	return msgs
}

// AskCommit answers a custom user question about a commit using OpenAIClient.
func (c *OpenAIClient) AskCommit(ctx context.Context, req AskCommitRequest) (string, error) {
	if strings.TrimSpace(req.Question) == "" {
		return "", errors.New("question cannot be empty")
	}
	return c.chatMessages(ctx, buildAskCommitMessages(req))
}

// AskCommit produces a deterministic offline answer for --mock-ai mode and unit tests.
func (m *MockClient) AskCommit(ctx context.Context, req AskCommitRequest) (string, error) {
	if m.Delay > 0 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(m.Delay):
		}
	}
	q := strings.TrimSpace(req.Question)
	if q == "" {
		return "", errors.New("question cannot be empty")
	}

	fileCount := 0
	for _, line := range strings.Split(req.Diff.Stat, "\n") {
		if strings.Contains(line, "|") {
			fileCount++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Mock 回答 %s] 针对问题「%s」：\n", req.Commit.ShortHash, q)
	fmt.Fprintf(&b, "• 提交主题：%s（作者：%s）\n", req.Commit.Subject, req.Commit.Author)
	fmt.Fprintf(&b, "• 变更范围：共检测到 %d 个变更文件", fileCount)
	if len(req.History) > 0 {
		fmt.Fprintf(&b, "（已附带前 %d 轮上下文）", len(req.History))
	}
	b.WriteString("。")
	return b.String(), nil
}
