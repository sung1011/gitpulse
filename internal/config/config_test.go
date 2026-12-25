package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeBaseURL(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com":         "https://api.example.com/v1",
		"https://api.example.com/":        "https://api.example.com/v1",
		"https://api.example.com/v1":      "https://api.example.com/v1",
		"https://api.example.com/v1/":     "https://api.example.com/v1",
		"http://localhost:3000":           "http://localhost:3000/v1",
		"https://api.example.com/v1beta":  "https://api.example.com/v1beta",
	}
	for in, want := range cases {
		if got := NormalizeBaseURL(in); got != want {
			t.Errorf("NormalizeBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadNewAPIEnvAndToml(t *testing.T) {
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

	// Verify TOML config file is respected when env vars are unset.
	t.Setenv("NEWAPI_BASE_URL", "")
	t.Setenv("NEWAPI_API_KEY", "")
	t.Setenv("NEWAPI_MODEL", "")

	tmp := filepath.Join(t.TempDir(), "config.toml")
	content := `
base_url = "https://relay.example.com"
api_key = "sk-from-toml"
model = "claude-sonnet-4"
`
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(tmp)
	if err != nil {
		t.Fatalf("Load(toml) failed: %v", err)
	}
	if cfg2.BaseURL != "https://relay.example.com/v1" || cfg2.APIKey != "sk-from-toml" || cfg2.Model != "claude-sonnet-4" {
		t.Fatalf("unexpected toml config: %+v", cfg2)
	}

	yamlPath := filepath.Join(t.TempDir(), "config.yaml")
	yamlContent := `
base_url: https://yaml-relay.example.com
api_key: sk-from-yaml
model: gemini-2.5-flash
limit: 15
`
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg3, err := Load(yamlPath)
	if err != nil {
		t.Fatalf("Load(yaml) failed: %v", err)
	}
	if cfg3.BaseURL != "https://yaml-relay.example.com/v1" || cfg3.APIKey != "sk-from-yaml" || cfg3.Model != "gemini-2.5-flash" || cfg3.Limit != 15 {
		t.Fatalf("unexpected yaml config: %+v", cfg3)
	}
}
