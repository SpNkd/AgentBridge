package adapters

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
)

// CodexAdapter imports sessions and instructions from OpenAI Codex CLI/Desktop (~/.codex).
type CodexAdapter struct {
	CustomHome string
}

func (a *CodexAdapter) Name() model.AgentProvider { return model.ProviderCodex }
func (a *CodexAdapter) DisplayName() string       { return "Codex CLI/Desktop" }

func (a *CodexAdapter) Home() string {
	if a.CustomHome != "" {
		return a.CustomHome
	}
	if env := os.Getenv("CODEX_HOME"); env != "" {
		return env
	}
	return filepath.Join(homeDir(), ".codex")
}

func (a *CodexAdapter) ScanTargets() []ScanTarget {
	var targets []ScanTarget
	for _, sub := range []string{"sessions", "archived_sessions"} {
		p := filepath.Join(a.Home(), sub)
		targets = append(targets, ScanTarget{
			Provider: model.ProviderCodex,
			Path:     p,
			EnvVar:   "CODEX_HOME",
			Exists:   dirExists(p),
		})
	}
	return targets
}

func (a *CodexAdapter) DiscoverSessions() ([]DiscoveredSession, error) {
	var sessions []DiscoveredSession
	seen := map[string]bool{}
	for _, sub := range []string{"sessions", "archived_sessions"} {
		root := filepath.Join(a.Home(), sub)
		if !dirExists(root) {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			sess := a.peekSession(path)
			if sess.ID != "" && !seen[sess.ID] {
				seen[sess.ID] = true
				sessions = append(sessions, sess)
			}
			return nil
		})
	}
	return sessions, nil
}

func (a *CodexAdapter) peekSession(path string) DiscoveredSession {
	info, err := os.Stat(path)
	if err != nil {
		return DiscoveredSession{}
	}
	sess := DiscoveredSession{
		ID:         strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		Agent:      model.ProviderCodex,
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
	for i := 0; i < 30 && sc.Scan(); i++ {
		var line struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		if ts := parseTimeFlexible(line.Timestamp); !ts.IsZero() && sess.StartedAt.IsZero() {
			sess.StartedAt = ts
		}
		if line.Type == "session_meta" {
			var meta struct {
				ID  string `json:"id"`
				CWD string `json:"cwd"`
			}
			if json.Unmarshal(line.Payload, &meta) == nil {
				if meta.ID != "" {
					sess.ID = meta.ID
				}
				if meta.CWD != "" {
					sess.Workspace = meta.CWD
				}
			}
			break
		}
	}
	return sess
}

func (a *CodexAdapter) ImportIncremental(sess DiscoveredSession, wm index.Watermark) (ImportResult, error) {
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
		evs := parseCodexLine(sess, lineNum, raw)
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
			Agent:        model.ProviderCodex,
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
			Agent:      string(model.ProviderCodex),
			SessionID:  sess.ID,
			ByteOffset: newOffset,
			LineCount:  startLine + int64(len(lines)),
			ModTimeNs:  mtime,
			FileSize:   size,
		},
	}, nil
}

func parseCodexLine(sess DiscoveredSession, lineNum int64, raw string) []model.Event {
	var line struct {
		Timestamp string          `json:"timestamp"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if json.Unmarshal([]byte(raw), &line) != nil {
		return nil
	}
	ts := parseTimeFlexible(line.Timestamp)
	if ts.IsZero() {
		ts = sess.UpdatedAt
	}
	var out []model.Event
	addEvent := func(evType model.EventType, title, content string) {
		content = strings.TrimSpace(content)
		if content == "" {
			return
		}
		out = append(out, model.Event{
			ID:        deterministicEventID(model.ProviderCodex, sess.ID, lineNum, evType, title+content),
			SessionID: sess.ID,
			Agent:     model.ProviderCodex,
			Type:      evType,
			Title:     title,
			Content:   content,
			Timestamp: ts,
			Provenance: model.Provenance{
				Source:     fmt.Sprintf("%s#L%d", sess.SourceFile, lineNum),
				Agent:      model.ProviderCodex,
				SessionID:  sess.ID,
				Timestamp:  ts,
				Confidence: model.ConfidenceObserved,
			},
		})
	}

	switch line.Type {
	case "event_msg":
		var ev struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if json.Unmarshal(line.Payload, &ev) == nil {
			switch ev.Type {
			case "user_message":
				addEvent(model.EventUserMessage, "User prompt", ev.Message)
			case "agent_message":
				addEvent(model.EventAgentMessage, "Codex response", ev.Message)
			}
		}
	case "response_item":
		var item struct {
			Type      string `json:"type"`
			Role      string `json:"role"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Output    string `json:"output"`
			Content   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(line.Payload, &item) == nil {
			switch item.Type {
			case "message":
				var texts []string
				for _, c := range item.Content {
					if c.Text != "" {
						texts = append(texts, c.Text)
					}
				}
				joined := strings.Join(texts, "\n")
				if item.Role == "user" {
					addEvent(model.EventUserMessage, "User prompt", joined)
				} else if item.Role == "assistant" {
					addEvent(model.EventAgentMessage, "Codex response", joined)
				}
			case "function_call", "custom_tool_call":
				addEvent(model.EventToolCall, "Tool: "+item.Name, truncateText(item.Arguments, 512))
			case "function_call_output", "custom_tool_call_output":
				addEvent(model.EventCommandResult, "Tool output", truncateText(item.Output, 512))
			}
		}
	}
	return out
}

func (a *CodexAdapter) DiscoverMemory(projectRoot string) ([]model.MemoryEntry, error) {
	var paths []string
	if projectRoot != "" {
		paths = append(paths,
			filepath.Join(projectRoot, "AGENTS.md"),
			filepath.Join(projectRoot, "AGENTS.override.md"),
		)
		paths = append(paths, collectRuleFiles(filepath.Join(projectRoot, ".codex", "rules"))...)
	}
	return readSafeMarkdownMemories(model.ProviderCodex, "project_instruction", paths), nil
}
