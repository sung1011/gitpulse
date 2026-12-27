package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sung1011/gitpulse/internal/git"
)

func TestParseSummary(t *testing.T) {
	raw := "```json\n{\"type\":\"feat\",\"risk\":\"high\",\"risk_reason\":\"修改鉴权逻辑\",\"brief\":\"新增用户鉴权中间件\",\"details\":[\"校验 JWT\",\"补充单元测试\"]}\n```"
	s := ParseSummary(raw)
	if s.Type != "feat" || s.Risk != "high" || s.RiskReason != "修改鉴权逻辑" {
		t.Fatalf("unexpected type/risk: %+v", s)
	}
	if s.Brief != "新增用户鉴权中间件" {
		t.Fatalf("unexpected brief: %q", s.Brief)
	}
	if len(s.Details) != 2 {
		t.Fatalf("expected 2 details, got %d", len(s.Details))
	}

	plain := ParseSummary("修复空指针异常\n- 增加判空逻辑")
	if plain.Brief != "修复空指针异常" || len(plain.Details) != 1 || plain.Type != "chore" || plain.Risk != "low" {
		t.Fatalf("unexpected plain fallback: %+v", plain)
	}
}

func TestOpenAIClientSummarize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected auth header: %s", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"role":    "assistant",
						"content": `{"brief":"优化配置加载逻辑","details":["默认接入 Gemini 接口"]}`,
					},
				},
			},
		})
	}))
	defer srv.Close()

	client := NewOpenAIClient(srv.URL, "test-key", "gemini-2.5-flash")
	sum, err := client.Summarize(context.Background(), SummarizeRequest{
		Commit:   git.Commit{ShortHash: "abc1234", Author: "Alice", Subject: "feat: config"},
		Diff:     git.CommitDiff{Stat: "config.go | 10 +++", Diff: "+BaseURL = ..."},
		Language: "zh-CN",
	})
	if err != nil {
		t.Fatalf("Summarize failed: %v", err)
	}
	if sum.Brief != "优化配置加载逻辑" {
		t.Fatalf("unexpected brief: %q", sum.Brief)
	}
}

func TestOpenAIClientRateLimitError(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rpm exceeded"}`))
	}))
	defer srv.Close()

	client := NewOpenAIClient(srv.URL, "test-key", "gemini-2.5-flash")
	client.backoffBase = 5 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := client.Summarize(ctx, SummarizeRequest{
		Commit: git.Commit{ShortHash: "abc1234", Author: "Alice", Subject: "feat: test"},
	})
	var rlErr *RateLimitError
	if !errors.As(err, &rlErr) {
		t.Fatalf("expected RateLimitError, got %T: %v", err, err)
	}
	if rlErr.StatusCode != http.StatusTooManyRequests || attempts != 3 {
		t.Fatalf("expected 3 attempts and HTTP 429, got attempts=%d status=%d", attempts, rlErr.StatusCode)
	}
	if d := parseRetryAfter("12"); d != 12*time.Second {
		t.Fatalf("expected Retry-After 12s, got %v", d)
	}
}

func TestOpenAIClientAskCommitMultiTurn(t *testing.T) {
	var received chatCompletionRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode request failed: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"role":    "assistant",
						"content": "该改动通过互斥锁保护了共享 map，暂无竞态问题。",
					},
				},
			},
		})
	}))
	defer srv.Close()

	client := NewOpenAIClient(srv.URL, "test-key", "gemini-2.5-flash")

	// Empty question should return an error without calling upstream.
	if _, err := client.AskCommit(context.Background(), AskCommitRequest{Question: "   "}); err == nil {
		t.Fatal("expected error for empty question")
	}

	ans, err := client.AskCommit(context.Background(), AskCommitRequest{
		Commit: git.Commit{
			Hash:      "abcdef123456",
			ShortHash: "abcdef1",
			Author:    "Alice",
			Date:      time.Now(),
			Subject:   "fix: lock map writes",
		},
		Diff: git.CommitDiff{
			Stat: "pool.go | 6 ++++--",
			Diff: "+mu.Lock()\n+defer mu.Unlock()\n" + "0123456789abcdefghijklmnopqrstuvwxyz",
		},
		Summary: &Summary{
			Type:  "fix",
			Risk:  "medium",
			Brief: "修复并发写入竞态",
		},
		History: []AskCommitTurn{
			{Question: "改了哪些文件?", Answer: "仅修改了 pool.go"},
		},
		Question:     "还有其他并发风险吗?",
		Language:     "zh-CN",
		MaxDiffChars: 24,
	})
	if err != nil {
		t.Fatalf("AskCommit failed: %v", err)
	}
	if ans != "该改动通过互斥锁保护了共享 map，暂无竞态问题。" {
		t.Fatalf("unexpected answer: %q", ans)
	}
	// Expect system + user(context + Q1) + assistant(A1) + user(Q2) = 4 messages.
	if len(received.Messages) != 4 {
		t.Fatalf("expected 4 chat messages for 1-turn history, got %d: %+v", len(received.Messages), received.Messages)
	}
	if received.Messages[0].Role != "system" || received.Messages[1].Role != "user" ||
		received.Messages[2].Role != "assistant" || received.Messages[3].Role != "user" {
		t.Fatalf("unexpected message roles: %+v", received.Messages)
	}
	if received.Messages[3].Content != "还有其他并发风险吗?" {
		t.Fatalf("unexpected latest user message: %q", received.Messages[3].Content)
	}

	mockAns, err := (&MockClient{}).AskCommit(context.Background(), AskCommitRequest{
		Commit:   git.Commit{ShortHash: "abcdef1", Author: "Alice", Subject: "fix: lock"},
		Diff:     git.CommitDiff{Stat: "pool.go | 6 ++++--"},
		History:  []AskCommitTurn{{Question: "Q1", Answer: "A1"}},
		Question: "测试追问",
	})
	if err != nil || mockAns == "" {
		t.Fatalf("MockClient.AskCommit failed: ans=%q err=%v", mockAns, err)
	}
}
