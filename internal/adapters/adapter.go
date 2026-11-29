package adapters

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/config"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/security"
)

// ScanTarget describes a local directory an adapter inspects.
type ScanTarget struct {
	Provider model.AgentProvider `json:"provider"`
	Path     string              `json:"path"`
	EnvVar   string              `json:"env_var,omitempty"`
	Exists   bool                `json:"exists"`
}

// DiscoveredSession describes a session file found in a provider's local store.
type DiscoveredSession struct {
	ID         string
	Agent      model.AgentProvider
	Workspace  string
	SourceFile string
	Title      string
	StartedAt  time.Time
	UpdatedAt  time.Time
}

// ImportResult holds newly parsed events and the updated watermark.
type ImportResult struct {
	Meta         model.SessionMeta
	Events       []model.Event
	NewWatermark index.Watermark
	SkippedBytes int64
}

// Adapter defines the contract for each supported AI coding agent provider.
type Adapter interface {
	Name() model.AgentProvider
	DisplayName() string
	Home() string
	ScanTargets() []ScanTarget
	DiscoverSessions() ([]DiscoveredSession, error)
	ImportIncremental(sess DiscoveredSession, wm index.Watermark) (ImportResult, error)
	DiscoverMemory(projectRoot string) ([]model.MemoryEntry, error)
}

// ProjectSessionAdapter can scope session discovery before touching unrelated
// projects' session metadata.
type ProjectSessionAdapter interface {
	DiscoverProjectSessions(model.Project) ([]DiscoveredSession, error)
}

// Registry returns all configured provider adapters.
func Registry(cfg config.Config) []Adapter {
	return []Adapter{
		&ClaudeAdapter{CustomHome: cfg.Providers.ClaudeHome},
		&CodexAdapter{CustomHome: cfg.Providers.CodexHome},
		&GeminiAdapter{CustomHome: cfg.Providers.GeminiHome},
		&AntigravityAdapter{CustomHome: cfg.Providers.AntigravityHome},
		&OpenCodeAdapter{CustomHome: cfg.Providers.OpenCodeHome},
	}
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

func deterministicEventID(agent model.AgentProvider, sessionID string, seq int64, evType model.EventType, content string) string {
	prefix := content
	if len(prefix) > 128 {
		prefix = prefix[:128]
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%s|%s", agent, sessionID, seq, evType, prefix)))
	return hex.EncodeToString(sum[:12])
}

func parseTimeFlexible(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000Z",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// readCompleteLinesFromOffset reads only complete '\n'-terminated lines starting at offset.
// If the file shrank (e.g. rewritten), offset resets to 0.
// Partially written trailing lines without '\n' are NOT consumed so the next sync picks them up.
func readCompleteLinesFromOffset(path string, offset int64) ([]string, int64, int64, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, offset, 0, 0, err
	}
	size := info.Size()
	mtime := info.ModTime().UnixNano()
	if offset < 0 || offset > size {
		offset = 0
	}
	if offset == size {
		return nil, offset, mtime, size, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, offset, mtime, size, err
	}
	defer func() { _ = f.Close() }()

	if _, err := f.Seek(offset, 0); err != nil {
		return nil, offset, mtime, size, err
	}
	buf := make([]byte, size-offset)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return nil, offset, mtime, size, err
	}
	buf = buf[:n]

	lastNL := -1
	for i := len(buf) - 1; i >= 0; i-- {
		if buf[i] == '\n' {
			lastNL = i
			break
		}
	}
	if lastNL < 0 {
		// Partial line only; do not advance offset.
		return nil, offset, mtime, size, nil
	}

	complete := string(buf[:lastNL])
	lines := strings.Split(complete, "\n")
	newOffset := offset + int64(lastNL) + 1
	return lines, newOffset, mtime, size, nil
}

func readSafeMarkdownMemories(agent model.AgentProvider, category string, paths []string) []model.MemoryEntry {
	var out []model.MemoryEntry
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" || seen[p] || security.IsCredentialFile(p) {
			continue
		}
		seen[p] = true
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > 512*1024 {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			continue
		}
		out = append(out, model.MemoryEntry{
			Title:    filepath.Base(p),
			Category: category,
			Content:  text,
			Provenance: model.Provenance{
				Source:     p,
				Agent:      agent,
				Timestamp:  info.ModTime().UTC(),
				Confidence: model.ConfidenceConfirmed,
			},
		})
	}
	return out
}

func collectRuleFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if strings.HasSuffix(name, ".md") || strings.HasSuffix(name, ".rules") || strings.HasSuffix(name, ".txt") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func truncateText(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
