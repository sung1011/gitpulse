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
primary_repo: ~/workspace/server
watch_repos:
  - ~/workspace/client
  - path: /tmp/proto
  - path: /tmp/admin
    name: admin-panel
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
	if cfg2.PrimaryRepo == nil || cfg2.PrimaryRepo.Name != "" || !strings.HasSuffix(cfg2.PrimaryRepo.Path, "/workspace/server") {
		t.Fatalf("unexpected primary_repo: %+v", cfg2.PrimaryRepo)
	}
	if len(cfg2.WatchRepos) != 3 ||
		cfg2.WatchRepos[0].Name != "" ||
		cfg2.WatchRepos[1].Path != "/tmp/proto" || cfg2.WatchRepos[1].Name != "" ||
		cfg2.WatchRepos[2].Name != "admin-panel" {
		t.Fatalf("unexpected watch_repos: %+v", cfg2.WatchRepos)
	}
}
