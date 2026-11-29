package adapters

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
)

// ClaudeAdapter imports sessions and memory from Claude Code (~/.claude).
type ClaudeAdapter struct {
	CustomHome string
}

func (a *ClaudeAdapter) Name() model.AgentProvider { return model.ProviderClaude }
func (a *ClaudeAdapter) DisplayName() string       { return "Claude Code" }

func (a *ClaudeAdapter) Home() string {
	if a.CustomHome != "" {
		return a.CustomHome
	}
	if env := os.Getenv("CLAUDE_HOME"); env != "" {
		return env
	}
	return filepath.Join(homeDir(), ".claude")
}

func (a *ClaudeAdapter) ScanTargets() []ScanTarget {
	p := filepath.Join(a.Home(), "projects")
	return []ScanTarget{{
		Provider: model.ProviderClaude,
		Path:     p,
		EnvVar:   "CLAUDE_HOME",
		Exists:   dirExists(p),
	}}
}

func (a *ClaudeAdapter) DiscoverSessions() ([]DiscoveredSession, error) {
	projectsDir := filepath.Join(a.Home(), "projects")
	if !dirExists(projectsDir) {
		return nil, nil
	}
	var sessions []DiscoveredSession
	// Walk projectsDir (following symlinked root if needed).
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil, err
	}
	for _, projEntry := range entries {
		if !projEntry.IsDir() {
			continue
		}
		subDir := filepath.Join(projectsDir, projEntry.Name())
		files, err := os.ReadDir(subDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			fullPath := filepath.Join(subDir, f.Name())
			sess := a.peekSession(fullPath, strings.TrimSuffix(f.Name(), ".jsonl"))
			if sess.ID != "" {
				sessions = append(sessions, sess)
			}
		}
	}
	return sessions, nil
}

func (a *ClaudeAdapter) peekSession(path, fallbackID string) DiscoveredSession {
	info, err := os.Stat(path)
	if err != nil {
		return DiscoveredSession{}
	}
	sess := DiscoveredSession{
		ID:         fallbackID,
		Agent:      model.ProviderClaude,
		SourceFile: path,
		UpdatedAt:  info.ModTime().UTC(),
	}
	f, err := os.Open(path)
	if err != nil {
		return sess
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), 2*1024*1024)
	for i := 0; i < 40 && sc.Scan(); i++ {
		var rec struct {
			SessionID string `json:"sessionId"`
			CWD       string `json:"cwd"`
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) == nil {
			if rec.SessionID != "" {
				sess.ID = rec.SessionID
			}
			if rec.CWD != "" && sess.Workspace == "" {
				sess.Workspace = rec.CWD
			}
			if ts := parseTimeFlexible(rec.Timestamp); !ts.IsZero() && sess.StartedAt.IsZero() {
				sess.StartedAt = ts
			}
			if sess.Workspace != "" && sess.ID != "" && !sess.StartedAt.IsZero() {
				break
			}
		}
	}
	return sess
}

func (a *ClaudeAdapter) ImportIncremental(sess DiscoveredSession, wm index.Watermark) (ImportResult, error) {
	lines, newOffset, mtime, size, err := readCompleteLinesFromOffset(sess.SourceFile, wm.ByteOffset)
	if err != nil {
		return ImportResult{}, err
	}
	startLine := wm.LineCount
	if newOffset < wm.ByteOffset {
		startLine = 0
	}

	var events []model.Event
	var firstPrompt, latestPrompt string
	var latestTS time.Time

	for i, raw := range lines {
		lineNum := startLine + int64(i) + 1
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		evs := parseClaudeLine(sess, lineNum, raw)
		for _, ev := range evs {
			events = append(events, ev)
			if ev.Type == model.EventUserMessage {
				if firstPrompt == "" {
					firstPrompt = truncateText(ev.Content, 160)
				}
				latestPrompt = truncateText(ev.Content, 160)
			}
			if ev.Timestamp.After(latestTS) {
				latestTS = ev.Timestamp
			}
		}
	}
	if latestTS.IsZero() {
		latestTS = sess.UpdatedAt
	}

	return ImportResult{
		Meta: model.SessionMeta{
			ID:           sess.ID,
			Agent:        model.ProviderClaude,
			SourceFile:   sess.SourceFile,
			Workspace:    sess.Workspace,
			FirstPrompt:  firstPrompt,
			LatestPrompt: latestPrompt,
			EventCount:   len(events),
			StartedAt:    sess.StartedAt,
			UpdatedAt:    latestTS,
			ImportedAt:   time.Now().UTC(),
		},
		Events: events,
		NewWatermark: index.Watermark{
			FilePath:   sess.SourceFile,
			Agent:      string(model.ProviderClaude),
			SessionID:  sess.ID,
			ByteOffset: newOffset,
			LineCount:  startLine + int64(len(lines)),
			ModTimeNs:  mtime,
			FileSize:   size,
		},
	}, nil
}

func parseClaudeLine(sess DiscoveredSession, lineNum int64, raw string) []model.Event {
	var rec struct {
		Type      string          `json:"type"`
		Timestamp string          `json:"timestamp"`
		IsMeta    bool            `json:"isMeta"`
		Message   json.RawMessage `json:"message"`
	}
	if json.Unmarshal([]byte(raw), &rec) != nil || rec.IsMeta {
		return nil
	}
	ts := parseTimeFlexible(rec.Timestamp)
	if ts.IsZero() {
		ts = sess.UpdatedAt
	}

	var msg struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if len(rec.Message) == 0 || json.Unmarshal(rec.Message, &msg) != nil {
		return nil
	}

	var out []model.Event
	addEvent := func(evType model.EventType, title, content string) {
		content = strings.TrimSpace(content)
		if content == "" {
			return
		}
		out = append(out, model.Event{
			ID:        deterministicEventID(model.ProviderClaude, sess.ID, lineNum, evType, title+content),
			SessionID: sess.ID,
			Agent:     model.ProviderClaude,
			Type:      evType,
			Title:     title,
			Content:   content,
			Timestamp: ts,
			Provenance: model.Provenance{
				Source:     fmt.Sprintf("%s#L%d", sess.SourceFile, lineNum),
				Agent:      model.ProviderClaude,
				SessionID:  sess.ID,
				Timestamp:  ts,
				Confidence: model.ConfidenceObserved,
			},
		})
	}

	var plain string
	if json.Unmarshal(msg.Content, &plain) == nil {
		if rec.Type == "user" {
			addEvent(model.EventUserMessage, "User prompt", plain)
		} else if rec.Type == "assistant" {
			addEvent(model.EventAgentMessage, "Claude response", plain)
		}
		return out
	}

	var blocks []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Name    string          `json:"name"`
		Input   json.RawMessage `json:"input"`
		Content json.RawMessage `json:"content"`
		IsError bool            `json:"is_error"`
	}
	if json.Unmarshal(msg.Content, &blocks) == nil {
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if rec.Type == "user" {
					addEvent(model.EventUserMessage, "User prompt", b.Text)
				} else if rec.Type == "assistant" {
					addEvent(model.EventAgentMessage, "Claude response", b.Text)
				}
			case "tool_use":
				addEvent(model.EventToolCall, "Tool: "+b.Name, truncateText(string(b.Input), 512))
			case "tool_result":
				evType := model.EventCommandResult
				if b.IsError {
					evType = model.EventError
				}
				addEvent(evType, "Tool result", truncateText(string(b.Content), 512))
			}
		}
	}
	return out
}

func (a *ClaudeAdapter) DiscoverMemory(projectRoot string) ([]model.MemoryEntry, error) {
	var paths []string
	if projectRoot != "" {
		paths = append(paths,
			filepath.Join(projectRoot, "CLAUDE.md"),
			filepath.Join(projectRoot, "CLAUDE.local.md"),
			filepath.Join(projectRoot, ".claude", "CLAUDE.md"),
		)
		paths = append(paths, collectRuleFiles(filepath.Join(projectRoot, ".claude", "rules"))...)
	}
	return readSafeMarkdownMemories(model.ProviderClaude, "project_instruction", paths), nil
}
