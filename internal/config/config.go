package config

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	DefaultNewAPIBaseURL = "http://localhost:3000/v1"
	DefaultNewAPIModel   = "gemini-2.5-flash"
	DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	DefaultOpenAIBaseURL = "https://api.openai.com/v1"
	DefaultOpenAIModel   = "gpt-4o-mini"
)

// RepoConfig defines a monitored Git repository entry in config.yaml.
// Format: "<path>" or "<path> as <alias>" (alias is optional; defaults to folder name).
type RepoConfig struct {
	Name string
	Path string
}

// ParseRepoSpec parses "<path>" or "<path> as <alias>" into a RepoConfig.
func ParseRepoSpec(raw string) RepoConfig {
	s := strings.TrimSpace(raw)
	if s == "" {
		return RepoConfig{}
	}
	lower := strings.ToLower(s)
	if idx := strings.LastIndex(lower, " as "); idx > 0 {
		pathPart := strings.TrimSpace(s[:idx])
		namePart := strings.TrimSpace(s[idx+4:])
		if pathPart != "" && namePart != "" {
			return RepoConfig{Path: pathPart, Name: namePart}
		}
	}
	return RepoConfig{Path: s}
}

// UnmarshalYAML decodes a single-line repo entry ("<path>" or "<path> as <alias>").
func (r *RepoConfig) UnmarshalYAML(value *yaml.Node) error {
	var raw string
	if err := value.Decode(&raw); err != nil {
		return err
	}
	*r = ParseRepoSpec(raw)
	return nil
}

// Config holds runtime settings for gitpulse.
type Config struct {
	APIKey               string       `yaml:"api_key"`
	BaseURL              string       `yaml:"base_url"`
	Model                string       `yaml:"model"`
	Limit                int          `yaml:"limit"`
	MaxDiffChars         int          `yaml:"max_diff_chars"`
	Concurrency          int          `yaml:"concurrency"`
	OutputFile           string       `yaml:"output_file"`
	StorePath            string       `yaml:"store_path"`
	Language             string       `yaml:"language"`
	ExcludePatterns      []string     `yaml:"exclude_patterns"`
	Repos                []RepoConfig `yaml:"repos"`
	BackgroundSummarize  *bool        `yaml:"background_summarize"`
	FetchIntervalSeconds *int         `yaml:"fetch_interval_seconds"`
	RequestIntervalMs    *int         `yaml:"request_interval_ms"`
}

// FetchInterval returns the periodic remote fetch interval in seconds (default 60; <=0 disables auto-fetch).
func (c Config) FetchInterval() int {
	if c.FetchIntervalSeconds == nil {
		return 60
	}
	return *c.FetchIntervalSeconds
}

// RequestInterval returns the minimum delay between AI API calls in milliseconds (default 600; <=0 disables pacing).
func (c Config) RequestInterval() int {
	if c.RequestIntervalMs == nil {
		return 600
	}
	return *c.RequestIntervalMs
}

// ShouldBackgroundSummarize returns whether secondary repos summarize new commits in the background (default false).
func (c Config) ShouldBackgroundSummarize() bool {
	if c.BackgroundSummarize == nil {
		return false
	}
	return *c.BackgroundSummarize
}

// ExpandPath expands a leading "~" to the user's home directory.
func ExpandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// DefaultConfig returns sensible defaults tuned for New API (OpenAI-compatible gateway).
func DefaultConfig() Config {
	return Config{
		BaseURL:      DefaultNewAPIBaseURL,
		Model:        DefaultNewAPIModel,
		Limit:        20,
		MaxDiffChars: 12000,
		Concurrency:  3,
		StorePath:    defaultStorePath(),
		Language:     "zh-CN",
	}
}

func defaultStorePath() string {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "gitpulse", "gitpulse.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "gitpulse.json"
	}
	return filepath.Join(home, ".local", "share", "gitpulse", "gitpulse.json")
}

func defaultConfigDir() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "gitpulse")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gitpulse")
}

func findDefaultConfigFile() string {
	dir := defaultConfigDir()
	if dir == "" {
		return ""
	}
	for _, name := range []string{"config.yaml", "config.yml"} {
		candidate := filepath.Join(dir, name)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func decodeConfigFile(path string) (Config, error) {
	var fileCfg Config
	data, err := os.ReadFile(path)
	if err != nil {
		return fileCfg, err
	}
	if err := yaml.Unmarshal(data, &fileCfg); err != nil {
		return fileCfg, err
	}
	return fileCfg, nil
}

// NormalizeBaseURL appends /v1 when a New API base URL has no path (e.g. https://api.example.com).
func NormalizeBaseURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return trimmed
	}
	if u.Path == "" || u.Path == "/" {
		return trimmed + "/v1"
	}
	return trimmed
}

// Load reads configuration from optional YAML file and environment variables.
// Priority: GITPULSE_* > NEWAPI_* > OPENAI_* / GEMINI_* > config.yaml > defaults.
func Load(configPath string) (Config, error) {
	cfg := DefaultConfig()

	path := configPath
	if path == "" {
		path = findDefaultConfigFile()
	}

	fileHasBaseURL := false
	fileHasModel := false

	if path != "" {
		if _, err := os.Stat(path); err == nil {
			fileCfg, err := decodeConfigFile(path)
			if err != nil {
				return cfg, err
			}
			if fileCfg.APIKey != "" {
				cfg.APIKey = fileCfg.APIKey
			}
			if fileCfg.BaseURL != "" {
				cfg.BaseURL = NormalizeBaseURL(fileCfg.BaseURL)
				fileHasBaseURL = true
			}
			if fileCfg.Model != "" {
				cfg.Model = fileCfg.Model
				fileHasModel = true
			}
			if fileCfg.Limit > 0 {
				cfg.Limit = fileCfg.Limit
			}
			if fileCfg.MaxDiffChars > 0 {
				cfg.MaxDiffChars = fileCfg.MaxDiffChars
			}
			if fileCfg.Concurrency > 0 {
				cfg.Concurrency = fileCfg.Concurrency
			}
			if fileCfg.OutputFile != "" {
				cfg.OutputFile = fileCfg.OutputFile
			}
			if fileCfg.StorePath != "" {
				cfg.StorePath = ExpandPath(fileCfg.StorePath)
			}
			if fileCfg.Language != "" {
				cfg.Language = fileCfg.Language
			}
			if len(fileCfg.ExcludePatterns) > 0 {
				cfg.ExcludePatterns = fileCfg.ExcludePatterns
			}
			if len(fileCfg.Repos) > 0 {
				expanded := make([]RepoConfig, 0, len(fileCfg.Repos))
				for _, r := range fileCfg.Repos {
					if strings.TrimSpace(r.Path) == "" {
						continue
					}
					r.Path = ExpandPath(r.Path)
					expanded = append(expanded, r)
				}
				cfg.Repos = expanded
			}
			if fileCfg.BackgroundSummarize != nil {
				cfg.BackgroundSummarize = fileCfg.BackgroundSummarize
			}
			if fileCfg.FetchIntervalSeconds != nil {
				cfg.FetchIntervalSeconds = fileCfg.FetchIntervalSeconds
			}
			if fileCfg.RequestIntervalMs != nil {
				cfg.RequestIntervalMs = fileCfg.RequestIntervalMs
			}
		} else if configPath != "" {
			return cfg, err
		}
	}

	// Environment variable overrides.
	if v := os.Getenv("GITPULSE_API_KEY"); v != "" {
		cfg.APIKey = v
	} else if v := os.Getenv("NEWAPI_API_KEY"); v != "" {
		cfg.APIKey = v
	} else if v := os.Getenv("OPENAI_API_KEY"); v != "" {
		cfg.APIKey = v
		if !fileHasBaseURL && os.Getenv("GITPULSE_BASE_URL") == "" && os.Getenv("NEWAPI_BASE_URL") == "" {
			cfg.BaseURL = DefaultOpenAIBaseURL
		}
		if !fileHasModel && os.Getenv("GITPULSE_MODEL") == "" && os.Getenv("NEWAPI_MODEL") == "" {
			cfg.Model = DefaultOpenAIModel
		}
	} else if v := os.Getenv("GEMINI_API_KEY"); v != "" {
		cfg.APIKey = v
		if !fileHasBaseURL && os.Getenv("GITPULSE_BASE_URL") == "" && os.Getenv("NEWAPI_BASE_URL") == "" {
			cfg.BaseURL = DefaultGeminiBaseURL
		}
	}

	if v := os.Getenv("GITPULSE_BASE_URL"); v != "" {
		cfg.BaseURL = NormalizeBaseURL(v)
	} else if v := os.Getenv("NEWAPI_BASE_URL"); v != "" {
		cfg.BaseURL = NormalizeBaseURL(v)
	}

	if v := os.Getenv("GITPULSE_MODEL"); v != "" {
		cfg.Model = v
	} else if v := os.Getenv("NEWAPI_MODEL"); v != "" {
		cfg.Model = v
	}

	if v := os.Getenv("GITPULSE_STORE_PATH"); v != "" {
		cfg.StorePath = ExpandPath(v)
	}
	if v := os.Getenv("GITPULSE_OUTPUT"); v != "" {
		cfg.OutputFile = v
	}
	if v := os.Getenv("GITPULSE_LANGUAGE"); v != "" {
		cfg.Language = v
	}

	if cfg.Limit <= 0 {
		cfg.Limit = 20
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 3
	}
	if cfg.MaxDiffChars <= 0 {
		cfg.MaxDiffChars = 12000
	}

	return cfg, nil
}
