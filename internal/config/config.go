package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
	"github.com/sergpolozov/agentbridge/internal/security"
)

// Config holds user-level AgentBridge settings stored in ~/.agentbridge/config.toml.
type Config struct {
	HomeDir   string         `toml:"home_dir,omitempty"`
	Theme     string         `toml:"theme"`
	Sync      SyncConfig     `toml:"sync"`
	Security  SecurityConfig `toml:"security"`
	Providers ProviderPaths  `toml:"providers"`
}

// SyncConfig controls automatic and incremental import behavior.
type SyncConfig struct {
	AutoSyncOnContext bool `toml:"auto_sync_on_context"`
	WatchDebounceMs   int  `toml:"watch_debounce_ms"`
	MaxEventBytes     int  `toml:"max_event_bytes"`
}

// SecurityConfig controls secret redaction and global memory isolation.
type SecurityConfig struct {
	RedactSecrets        bool `toml:"redact_secrets"`
	AllowGlobalByDefault bool `toml:"allow_global_by_default"`
}

// ProviderPaths allows custom overrides for each agent's local data directory.
type ProviderPaths struct {
	ClaudeHome      string `toml:"claude_home,omitempty"`
	CodexHome       string `toml:"codex_home,omitempty"`
	GeminiHome      string `toml:"gemini_home,omitempty"`
	AntigravityHome string `toml:"antigravity_home,omitempty"`
	OpenCodeHome    string `toml:"opencode_home,omitempty"`
}

// Default returns a safe default configuration.
func Default() Config {
	return Config{
		Theme: "dark",
		Sync: SyncConfig{
			AutoSyncOnContext: true,
			WatchDebounceMs:   750,
			MaxEventBytes:     64 * 1024,
		},
		Security: SecurityConfig{
			RedactSecrets:        true,
			AllowGlobalByDefault: false,
		},
	}
}

// AgentBridgeHome returns the root data directory (~/.agentbridge or $AGENTBRIDGE_HOME).
func AgentBridgeHome() (string, error) {
	if env := os.Getenv("AGENTBRIDGE_HOME"); env != "" {
		return filepath.Clean(env), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".agentbridge"), nil
}

// Load reads config.toml from home, returning Default() if it does not exist yet.
func Load(home string) (Config, error) {
	cfg := Default()
	cfg.HomeDir = home
	path := filepath.Join(home, "config.toml")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return cfg, err
	}
	cfg.HomeDir = home
	if cfg.Sync.WatchDebounceMs <= 0 {
		cfg.Sync.WatchDebounceMs = 750
	}
	if cfg.Sync.MaxEventBytes <= 0 {
		cfg.Sync.MaxEventBytes = 64 * 1024
	}
	if cfg.Theme == "" {
		cfg.Theme = "dark"
	}
	return cfg, nil
}

// Save writes config.toml atomically with restricted permissions.
func Save(home string, cfg Config) error {
	if err := os.MkdirAll(home, security.DirPerm); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	path := filepath.Join(home, "config.toml")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), security.FilePerm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
