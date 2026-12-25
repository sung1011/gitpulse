package config

import (
	"os"
	"path/filepath"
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
background_summarize: false
primary_repo:
  name: server
  path: ~/workspace/server
watch_repos:
  - name: client
    path: ~/workspace/client
  - name: proto
    path: /tmp/proto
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
	if cfg2.ShouldBackgroundSummarize() {
		t.Fatalf("expected ShouldBackgroundSummarize=false")
	}
	if cfg2.PrimaryRepo == nil || cfg2.PrimaryRepo.Name != "server" || len(cfg2.WatchRepos) != 2 || cfg2.WatchRepos[1].Path != "/tmp/proto" {
		t.Fatalf("unexpected multi-repo config: primary=%+v watch=%+v", cfg2.PrimaryRepo, cfg2.WatchRepos)
	}
}
