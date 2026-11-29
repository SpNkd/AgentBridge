package adapters

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
)

// GeminiAdapter imports sessions and memory from Gemini CLI (~/.gemini).
type GeminiAdapter struct {
	CustomHome string
}

func (a *GeminiAdapter) Name() model.AgentProvider { return model.ProviderGemini }
func (a *GeminiAdapter) DisplayName() string       { return "Gemini CLI" }

func (a *GeminiAdapter) Home() string {
	if a.CustomHome != "" {
		return a.CustomHome
	}
	if env := os.Getenv("GEMINI_CLI_HOME"); env != "" {
		return env
	}
	return filepath.Join(homeDir(), ".gemini")
}

func (a *GeminiAdapter) ScanTargets() []ScanTarget {
	p := filepath.Join(a.Home(), "tmp")
	return []ScanTarget{{
		Provider: model.ProviderGemini,
		Path:     p,
		EnvVar:   "GEMINI_CLI_HOME",
		Exists:   dirExists(p),
	}}
}

func (a *GeminiAdapter) DiscoverSessions() ([]DiscoveredSession, error) {
	home := a.Home()
	tmpDir := filepath.Join(home, "tmp")
	if !dirExists(tmpDir) {
		return nil, nil
	}
	slugToWorkspace := loadGeminiProjectsMap(filepath.Join(home, "projects.json"))

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil, err
	}
	var sessions []DiscoveredSession
	for _, projEntry := range entries {
		if !projEntry.IsDir() {
			continue
		}
		projDir := filepath.Join(tmpDir, projEntry.Name())
		workspace := resolveGeminiWorkspace(projDir, projEntry.Name(), slugToWorkspace)
		chatsDir := filepath.Join(projDir, "chats")
		chatFiles, err := os.ReadDir(chatsDir)
		if err != nil {
			continue
		}
		for _, cf := range chatFiles {
			if cf.IsDir() || !strings.HasPrefix(cf.Name(), "session-") {
				continue
			}
			if !strings.HasSuffix(cf.Name(), ".json") && !strings.HasSuffix(cf.Name(), ".jsonl") {
				continue
			}
			full := filepath.Join(chatsDir, cf.Name())
			info, err := cf.Info()
			if err != nil {
				continue
			}
			sid := strings.TrimSuffix(strings.TrimSuffix(cf.Name(), ".jsonl"), ".json")
			sessions = append(sessions, DiscoveredSession{
				ID:         sid,
				Agent:      model.ProviderGemini,
				Workspace:  workspace,
				SourceFile: full,
				UpdatedAt:  info.ModTime().UTC(),
			})
		}
	}
	return sessions, nil
}

func loadGeminiProjectsMap(path string) map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var doc struct {
		Projects map[string]string `json:"projects"`
	}
	if json.Unmarshal(data, &doc) == nil {
		for absPath, slug := range doc.Projects {
			out[slug] = absPath
			sum := sha256.Sum256([]byte(absPath))
			out[hex.EncodeToString(sum[:])] = absPath
		}
	}
	return out
}

func resolveGeminiWorkspace(projDir, slug string, slugMap map[string]string) string {
	if data, err := os.ReadFile(filepath.Join(projDir, ".project_root")); err == nil {
		if p := strings.TrimSpace(string(data)); p != "" {
			return p
		}
	}
	if p, ok := slugMap[slug]; ok {
		return p
	}
	return ""
}

type geminiMessage struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Content   json.RawMessage `json:"content"`
	ToolCalls []struct {
		Name   string          `json:"name"`
		Args   json.RawMessage `json:"args"`
		Result json.RawMessage `json:"result"`
	} `json:"toolCalls"`
}

func (a *GeminiAdapter) ImportIncremental(sess DiscoveredSession, wm index.Watermark) (ImportResult, error) {
	info, err := os.Stat(sess.SourceFile)
	if err != nil {
		return ImportResult{}, err
	}
	if wm.FileSize == info.Size() && wm.ModTimeNs == info.ModTime().UnixNano() && wm.ByteOffset > 0 {
		return ImportResult{
			Meta: model.SessionMeta{
				ID:         sess.ID,
				Agent:      model.ProviderGemini,
				SourceFile: sess.SourceFile,
				Workspace:  sess.Workspace,
				UpdatedAt:  sess.UpdatedAt,
				ImportedAt: time.Now().UTC(),
			},
			NewWatermark: wm,
		}, nil
	}

	var msgs []geminiMessage
	sessionID := sess.ID
	if strings.HasSuffix(sess.SourceFile, ".jsonl") {
		sessionID, msgs = replayGeminiJSONL(sess.SourceFile, sessionID)
	} else {
		sessionID, msgs = readGeminiJSON(sess.SourceFile, sessionID)
	}

	var events []model.Event
	var firstPrompt, latestPrompt string
	var startedAt, latestTS time.Time

	for i, m := range msgs {
		ts := parseTimeFlexible(m.Timestamp)
		if ts.IsZero() {
			ts = info.ModTime().UTC()
		}
		if startedAt.IsZero() {
			startedAt = ts
		}
		if ts.After(latestTS) {
			latestTS = ts
		}
		text := extractGeminiContentText(m.Content)
		seq := int64(i + 1)
		switch m.Type {
		case "user":
			if text != "" {
				if firstPrompt == "" {
					firstPrompt = truncateText(text, 160)
				}
				latestPrompt = truncateText(text, 160)
				events = append(events, makeGeminiEvent(sess.SourceFile, sessionID, seq, model.EventUserMessage, "User prompt", text, ts))
			}
		case "gemini":
			if text != "" {
				events = append(events, makeGeminiEvent(sess.SourceFile, sessionID, seq, model.EventAgentMessage, "Gemini response", text, ts))
			}
			for _, tc := range m.ToolCalls {
				events = append(events, makeGeminiEvent(sess.SourceFile, sessionID, seq, model.EventToolCall, "Tool: "+tc.Name, truncateText(string(tc.Args), 512), ts))
			}
		case "error":
			if text != "" {
				events = append(events, makeGeminiEvent(sess.SourceFile, sessionID, seq, model.EventError, "Gemini error", text, ts))
			}
		}
	}
	if latestTS.IsZero() {
		latestTS = info.ModTime().UTC()
	}

	return ImportResult{
		Meta: model.SessionMeta{
			ID:           sessionID,
			Agent:        model.ProviderGemini,
			SourceFile:   sess.SourceFile,
			Workspace:    sess.Workspace,
			FirstPrompt:  firstPrompt,
			LatestPrompt: latestPrompt,
			EventCount:   len(events),
			StartedAt:    startedAt,
			UpdatedAt:    latestTS,
			ImportedAt:   time.Now().UTC(),
		},
		Events: events,
		NewWatermark: index.Watermark{
			FilePath:   sess.SourceFile,
			Agent:      string(model.ProviderGemini),
			SessionID:  sessionID,
			ByteOffset: info.Size(),
			LineCount:  int64(len(msgs)),
			ModTimeNs:  info.ModTime().UnixNano(),
			FileSize:   info.Size(),
		},
	}, nil
}

func makeGeminiEvent(sourceFile, sessionID string, seq int64, evType model.EventType, title, content string, ts time.Time) model.Event {
	return model.Event{
		ID:        deterministicEventID(model.ProviderGemini, sessionID, seq, evType, title+content),
		SessionID: sessionID,
		Agent:     model.ProviderGemini,
		Type:      evType,
		Title:     title,
		Content:   content,
		Timestamp: ts,
		Provenance: model.Provenance{
			Source:     fmt.Sprintf("%s#%d", sourceFile, seq),
			Agent:      model.ProviderGemini,
			SessionID:  sessionID,
			Timestamp:  ts,
			Confidence: model.ConfidenceObserved,
		},
	}
}

func readGeminiJSON(path, fallbackID string) (string, []geminiMessage) {
	data, err := os.ReadFile(path)
	if err != nil {
		return fallbackID, nil
	}
	var doc struct {
		SessionID string          `json:"sessionId"`
		Messages  []geminiMessage `json:"messages"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return fallbackID, nil
	}
	if doc.SessionID != "" {
		fallbackID = doc.SessionID
	}
	return fallbackID, doc.Messages
}

func replayGeminiJSONL(path, fallbackID string) (string, []geminiMessage) {
	f, err := os.Open(path)
	if err != nil {
		return fallbackID, nil
	}
	defer func() { _ = f.Close() }()

	var msgs []geminiMessage
	idxByID := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), 4*1024*1024)
	for sc.Scan() {
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var meta struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal([]byte(raw), &meta) == nil && meta.SessionID != "" {
			fallbackID = meta.SessionID
		}
		var setOp struct {
			Set *struct {
				Messages []geminiMessage `json:"messages"`
			} `json:"$set"`
			RewindTo string `json:"$rewindTo"`
		}
		if json.Unmarshal([]byte(raw), &setOp) == nil {
			if setOp.Set != nil && setOp.Set.Messages != nil {
				msgs = setOp.Set.Messages
				idxByID = map[string]int{}
				for i, m := range msgs {
					if m.ID != "" {
						idxByID[m.ID] = i
					}
				}
				continue
			}
			if setOp.RewindTo != "" {
				if idx, ok := idxByID[setOp.RewindTo]; ok {
					msgs = msgs[:idx]
					idxByID = map[string]int{}
					for i, m := range msgs {
						if m.ID != "" {
							idxByID[m.ID] = i
						}
					}
				}
				continue
			}
		}
		var m geminiMessage
		if json.Unmarshal([]byte(raw), &m) == nil && m.Type != "" {
			if m.ID != "" {
				if idx, ok := idxByID[m.ID]; ok {
					msgs[idx] = m
					continue
				}
				idxByID[m.ID] = len(msgs)
			}
			msgs = append(msgs, m)
		}
	}
	return fallbackID, msgs
}

func extractGeminiContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var out []string
		for _, p := range parts {
			if strings.TrimSpace(p.Text) != "" {
				out = append(out, p.Text)
			}
		}
		return strings.Join(out, "\n")
	}
	return ""
}

func (a *GeminiAdapter) DiscoverMemory(projectRoot string) ([]model.MemoryEntry, error) {
	var paths []string
	if projectRoot != "" {
		paths = append(paths,
			filepath.Join(projectRoot, "GEMINI.md"),
			filepath.Join(projectRoot, ".gemini", "GEMINI.md"),
		)
		paths = append(paths, collectRuleFiles(filepath.Join(projectRoot, ".gemini"))...)
	}
	return readSafeMarkdownMemories(model.ProviderGemini, "project_instruction", paths), nil
}
