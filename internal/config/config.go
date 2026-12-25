package config

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	DefaultNewAPIBaseURL = "http://localhost:3000/v1"
	DefaultNewAPIModel   = "gemini-2.5-flash"
	DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	DefaultOpenAIBaseURL = "https://api.openai.com/v1"
	DefaultOpenAIModel   = "gpt-4o-mini"
)

// Config holds runtime settings for gitpulse.
type Config struct {
	APIKey          string   `toml:"api_key"`
	BaseURL         string   `toml:"base_url"`
	Model           string   `toml:"model"`
	Limit           int      `toml:"limit"`
	MaxDiffChars    int      `toml:"max_diff_chars"`
	Concurrency     int      `toml:"concurrency"`
	OutputFile      string   `toml:"output_file"`
	DBPath          string   `toml:"db_path"`
	Language        string   `toml:"language"`
	ExcludePatterns []string `toml:"exclude_patterns"`
}

// DefaultConfig returns sensible defaults tuned for New API (OpenAI-compatible gateway).
func DefaultConfig() Config {
	return Config{
		BaseURL:      DefaultNewAPIBaseURL,
		Model:        DefaultNewAPIModel,
		Limit:        20,
		MaxDiffChars: 12000,
		Concurrency:  3,
		DBPath:       defaultDBPath(),
		Language:     "zh-CN",
	}
}

func defaultDBPath() string {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "gitpulse", "gitpulse.db")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "gitpulse.db"
	}
	return filepath.Join(home, ".local", "share", "gitpulse", "gitpulse.db")
}

func defaultConfigFilePath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "gitpulse", "config.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gitpulse", "config.toml")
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

// Load reads configuration from optional TOML file and environment variables.
// Priority: GITPULSE_* > NEWAPI_* > OPENAI_* / GEMINI_* > config.toml > defaults.
func Load(configPath string) (Config, error) {
	cfg := DefaultConfig()

	path := configPath
	if path == "" {
		path = defaultConfigFilePath()
	}

	fileHasBaseURL := false
	fileHasModel := false

	if path != "" {
		if _, err := os.Stat(path); err == nil {
			var fileCfg Config
			if _, err := toml.DecodeFile(path, &fileCfg); err != nil {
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
			if fileCfg.DBPath != "" {
				cfg.DBPath = fileCfg.DBPath
			}
			if fileCfg.Language != "" {
				cfg.Language = fileCfg.Language
			}
			if len(fileCfg.ExcludePatterns) > 0 {
				cfg.ExcludePatterns = fileCfg.ExcludePatterns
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

	if v := os.Getenv("GITPULSE_DB_PATH"); v != "" {
		cfg.DBPath = v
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
