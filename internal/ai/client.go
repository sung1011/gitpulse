package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Summarizer generates structured commit summaries and cross-repo Catch-Up briefings.
type Summarizer interface {
	Summarize(ctx context.Context, req SummarizeRequest) (Summary, error)
	SummarizeCatchUp(ctx context.Context, req CatchUpRequest) (string, error)
	ModelName() string
}

// OpenAIClient calls any OpenAI-compatible Chat Completions endpoint
// (Gemini, OpenAI, DeepSeek, OpenRouter, Ollama, etc.).
type OpenAIClient struct {
	baseURL    string
	apiKey     string
	model      string
	httpClient *http.Client
}

// NewOpenAIClient constructs a new OpenAI-compatible client.
func NewOpenAIClient(baseURL, apiKey, model string) *OpenAIClient {
	return &OpenAIClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		httpClient: &http.Client{
			Timeout: 45 * time.Second,
		},
	}
}

func (c *OpenAIClient) ModelName() string {
	return c.model
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
}

type chatCompletionResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// Summarize sends the commit diff to the configured LLM and parses the summary.
func (c *OpenAIClient) Summarize(ctx context.Context, req SummarizeRequest) (Summary, error) {
	raw, err := c.chatText(ctx, BuildSystemPrompt(req.Language), BuildUserPrompt(req))
	if err != nil {
		return Summary{}, err
	}
	return ParseSummary(raw), nil
}

func (c *OpenAIClient) chatText(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	if c.baseURL == "" {
		return "", errors.New("AI base_url is not configured")
	}
	if c.model == "" {
		return "", errors.New("AI model is not configured")
	}
	if c.apiKey == "" && !isLocalURL(c.baseURL) {
		return "", errors.New("API key missing (set NEWAPI_API_KEY or GITPULSE_API_KEY)")
	}

	payload := chatCompletionRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Temperature: 0.2,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	endpoint := c.baseURL + "/chat/completions"

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(1500 * time.Millisecond):
			}
		}

		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return "", err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if c.apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
		}

		resp, err := c.httpClient.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}

		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
		}

		var parsed chatCompletionResponse
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			return "", fmt.Errorf("decode response: %w", err)
		}
		if parsed.Error != nil {
			return "", errors.New(parsed.Error.Message)
		}
		if len(parsed.Choices) == 0 {
			return "", errors.New("empty choices in AI response")
		}

		return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
	}

	return "", lastErr
}

func isLocalURL(u string) bool {
	lower := strings.ToLower(u)
	return strings.Contains(lower, "localhost") || strings.Contains(lower, "127.0.0.1") || strings.Contains(lower, "::1")
}

// MockClient produces deterministic offline summaries for testing and --mock-ai mode.
type MockClient struct {
	Delay time.Duration
}

func (m *MockClient) ModelName() string {
	return "mock-ai"
}

func (m *MockClient) Summarize(ctx context.Context, req SummarizeRequest) (Summary, error) {
	if m.Delay > 0 {
		select {
		case <-ctx.Done():
			return Summary{}, ctx.Err()
		case <-time.After(m.Delay):
		}
	}

	fileLines := 0
	for _, line := range strings.Split(req.Diff.Stat, "\n") {
		if strings.Contains(line, "|") {
			fileLines++
		}
	}

	brief := fmt.Sprintf("[Mock] %s", req.Commit.Subject)
	details := []string{
		fmt.Sprintf("提交者：%s（%s）", req.Commit.Author, req.Commit.ShortHash),
		fmt.Sprintf("涉及 %d 个变更文件", fileLines),
	}
	if req.Diff.Truncated {
		details = append(details, "Diff 较长，已按阈值截断分析")
	}

	changeType := InferChangeTypeFromSubject(req.Commit.Subject)
	risk := "low"
	riskReason := ""
	lowerSubj := strings.ToLower(req.Commit.Subject)
	if strings.Contains(lowerSubj, "breaking") || strings.Contains(lowerSubj, "auth") || strings.Contains(lowerSubj, "migrate") {
		risk = "high"
		riskReason = "涉及核心/高风险变更"
	} else if changeType == "refactor" {
		risk = "medium"
		riskReason = "代码结构重构"
	}

	return Summary{
		Type:       changeType,
		Risk:       risk,
		RiskReason: riskReason,
		Brief:      brief,
		Details:    details,
	}, nil
}
