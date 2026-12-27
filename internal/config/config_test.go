package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeBaseURL(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com":        "https://api.example.com/v1",
		"https://api.example.com/":       "https://api.example.com/v1",
		"https://api.example.com/v1":     "https://api.example.com/v1",
		"https://api.example.com/v1/":    "https://api.example.com/v1",
		"http://localhost:3000":          "http://localhost:3000/v1",
		"https://api.example.com/v1beta": "https://api.example.com/v1beta",
	}
	for in, want := range cases {
		if got := NormalizeBaseURL(in); got != want {
			t.Errorf("NormalizeBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadNewAPIEnvAndYAML(t *testing.T) {
	t.Setenv("GITPULSE_API_KEY", "")
	t.Setenv("GITPULSE_BASE_URL", "")
	t.Setenv("GITPULSE_MODEL", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")

	t.Setenv("NEWAPI_BASE_URL", "https://newapi.myhost.com")
	t.Setenv("NEWAPI_API_KEY", "sk-newapi-123")
	t.Setenv("NEWAPI_MODEL", "gemini-2.5-flash")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.BaseURL != "https://newapi.myhost.com/v1" {
		t.Fatalf("unexpected BaseURL: %q", cfg.BaseURL)
	}
	if cfg.APIKey != "sk-newapi-123" {
		t.Fatalf("unexpected APIKey: %q", cfg.APIKey)
	}
	if cfg.Model != "gemini-2.5-flash" {
		t.Fatalf("unexpected Model: %q", cfg.Model)
	}
	if cfg.ShouldBackgroundSummarize() {
		t.Fatalf("expected default ShouldBackgroundSummarize=false")
	}
	if cfg.RequestInterval() != 600 {
		t.Fatalf("expected default RequestInterval=600, got %d", cfg.RequestInterval())
	}

	// Verify YAML config file is respected when env vars are unset.
	t.Setenv("NEWAPI_BASE_URL", "")
	t.Setenv("NEWAPI_API_KEY", "")
	t.Setenv("NEWAPI_MODEL", "")

	yamlPath := filepath.Join(t.TempDir(), "config.yaml")
	yamlContent := `
base_url: https://yaml-relay.example.com
api_key: sk-from-yaml
model: gemini-2.5-flash
limit: 15
background_summarize: true
request_interval_ms: 900
repos:
  - ~/workspace/server
  - ~/workspace/client
  - /tmp/proto as protocol
  - /tmp/my projects/admin as admin-panel
`
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(yamlPath)
	if err != nil {
		t.Fatalf("Load(yaml) failed: %v", err)
	}
	if cfg2.BaseURL != "https://yaml-relay.example.com/v1" || cfg2.APIKey != "sk-from-yaml" || cfg2.Model != "gemini-2.5-flash" || cfg2.Limit != 15 {
		t.Fatalf("unexpected yaml config: %+v", cfg2)
	}
	if !cfg2.ShouldBackgroundSummarize() {
		t.Fatalf("expected ShouldBackgroundSummarize=true from yaml")
	}
	if cfg2.RequestInterval() != 900 {
		t.Fatalf("expected RequestInterval=900 from yaml, got %d", cfg2.RequestInterval())
	}
	if len(cfg2.Repos) != 4 ||
		!strings.HasSuffix(cfg2.Repos[0].Path, "/workspace/server") || cfg2.Repos[0].Name != "" ||
		cfg2.Repos[2].Path != "/tmp/proto" || cfg2.Repos[2].Name != "protocol" ||
		cfg2.Repos[3].Path != "/tmp/my projects/admin" || cfg2.Repos[3].Name != "admin-panel" {
		t.Fatalf("unexpected repos config: %+v", cfg2.Repos)
	}
}
