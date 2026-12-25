package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
