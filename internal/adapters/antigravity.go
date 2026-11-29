package adapters

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
)

// AntigravityAdapter imports transcripts and workspace rules from Google Antigravity CLI/Desktop.
// It reads only the unencrypted transcript JSONL mirrors and summary metadata, never private encrypted blobs.
type AntigravityAdapter struct {
	CustomHome string
}

var antigravityInjectedRe = regexp.MustCompile(`^<[A-Z][A-Z0-9_]*>`)

// Summary protobuf strings can be followed by C1 control bytes (for example
// 0x92). The regexp stops at valid control code points; trimProtobufURI also
// stops at raw invalid UTF-8 bytes from the binary protobuf payload.
var fileURIRe = regexp.MustCompile(`file://[^\x00-\x20\x7f-\x9f"'<>]+`)
var uuidRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

func (a *AntigravityAdapter) Name() model.AgentProvider { return model.ProviderAntigravity }
func (a *AntigravityAdapter) DisplayName() string       { return "Antigravity CLI/Desktop" }

func (a *AntigravityAdapter) Home() string {
	if a.CustomHome != "" {
		return a.CustomHome
	}
	if env := os.Getenv("ANTIGRAVITY_HOME"); env != "" {
		return env
	}
	return filepath.Join(homeDir(), ".gemini")
}

func (a *AntigravityAdapter) ScanTargets() []ScanTarget {
	home := a.Home()
	var targets []ScanTarget
	for _, surface := range []string{"antigravity-cli", "antigravity-ide", "antigravity"} {
		p := filepath.Join(home, surface, "brain")
		targets = append(targets, ScanTarget{
			Provider: model.ProviderAntigravity,
			Path:     p,
			EnvVar:   "ANTIGRAVITY_HOME",
			Exists:   dirExists(p),
		})
	}
	return targets
}

func (a *AntigravityAdapter) DiscoverSessions() ([]DiscoveredSession, error) {
	home := a.Home()
	workspaces := discoverAntigravityWorkspaces(home)
	seen := map[string]bool{}
	var sessions []DiscoveredSession

	for _, surface := range []string{"antigravity-cli", "antigravity-ide", "antigravity"} {
		brainDir := filepath.Join(home, surface, "brain")
		entries, err := os.ReadDir(brainDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || seen[e.Name()] {
				continue
			}
			logsDir := filepath.Join(brainDir, e.Name(), ".system_generated", "logs")
			transcript := filepath.Join(logsDir, "transcript_full.jsonl")
			if _, err := os.Stat(transcript); err != nil {
				transcript = filepath.Join(logsDir, "transcript.jsonl")
				if _, err := os.Stat(transcript); err != nil {
					continue
				}
			}
			info, err := os.Stat(transcript)
			if err != nil {
				continue
			}
			seen[e.Name()] = true
			sessions = append(sessions, DiscoveredSession{
				ID:         e.Name(),
				Agent:      model.ProviderAntigravity,
				Workspace:  workspaces[e.Name()],
				SourceFile: transcript,
				UpdatedAt:  info.ModTime().UTC(),
			})
		}
	}
	return sessions, nil
}

func discoverAntigravityWorkspaces(home string) map[string]string {
	out := map[string]string{}
	for _, surface := range []string{"antigravity", "antigravity-cli", "antigravity-ide"} {
		for _, pbName := range []string{"agyhub_summaries_proto.pb", "jetbox_summaries_proto.pb"} {
			pbPath := filepath.Join(home, surface, pbName)
			data, err := os.ReadFile(pbPath)
			if err != nil {
				continue
			}
			// Extract UUID -> nearby file:// URI associations from protobuf wire bytes.
			text := string(data)
			uuids := uuidRe.FindAllStringIndex(text, -1)
			for i, loc := range uuids {
				id := text[loc[0]:loc[1]]
				end := len(text)
				if i+1 < len(uuids) {
					end = uuids[i+1][0]
				}
				if end-loc[1] > 4096 {
					end = loc[1] + 4096
				}
				chunk := text[loc[1]:end]
				if uri := fileURIRe.FindString(chunk); uri != "" {
					uri = trimProtobufURI(uri)
					if u, err := url.Parse(uri); err == nil && u.Path != "" {
						out[id] = u.Path
					}
				}
			}
		}
	}
	return out
}

func trimProtobufURI(uri string) string {
	for i := 0; i < len(uri); {
		r, size := utf8.DecodeRuneInString(uri[i:])
		if unicode.IsControl(r) || (r == utf8.RuneError && size == 1) {
			return uri[:i]
		}
		i += size
	}
	return uri
}

func (a *AntigravityAdapter) ImportIncremental(sess DiscoveredSession, wm index.Watermark) (ImportResult, error) {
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
	var startedAt, latestTS time.Time

	for i, raw := range lines {
		lineNum := startLine + int64(i) + 1
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		ev, ok := parseAntigravityLine(sess, lineNum, raw)
		if !ok {
			continue
		}
		events = append(events, ev)
		if startedAt.IsZero() {
			startedAt = ev.Timestamp
		}
		if ev.Timestamp.After(latestTS) {
			latestTS = ev.Timestamp
		}
		if ev.Type == model.EventUserMessage {
			if firstPrompt == "" {
				firstPrompt = truncateText(ev.Content, 160)
			}
			latestPrompt = truncateText(ev.Content, 160)
		}
	}
	if latestTS.IsZero() {
		latestTS = sess.UpdatedAt
	}

	return ImportResult{
		Meta: model.SessionMeta{
			ID:           sess.ID,
			Agent:        model.ProviderAntigravity,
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
			Agent:      string(model.ProviderAntigravity),
			SessionID:  sess.ID,
			ByteOffset: newOffset,
			LineCount:  startLine + int64(len(lines)),
			ModTimeNs:  mtime,
			FileSize:   size,
		},
	}, nil
}

func parseAntigravityLine(sess DiscoveredSession, lineNum int64, raw string) (model.Event, bool) {
	var rec struct {
		StepIndex int    `json:"step_index"`
		Source    string `json:"source"`
		Type      string `json:"type"`
		Status    string `json:"status"`
		CreatedAt string `json:"created_at"`
		Content   string `json:"content"`
	}
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return model.Event{}, false
	}
	ts := parseTimeFlexible(rec.CreatedAt)
	if ts.IsZero() {
		ts = sess.UpdatedAt
	}

	var evType model.EventType
	var title string
	content := strings.TrimSpace(rec.Content)

	switch rec.Type {
	case "USER_INPUT":
		evType = model.EventUserMessage
		title = "User prompt"
		content = unwrapUserRequest(content)
	case "PLANNER_RESPONSE":
		evType = model.EventAgentMessage
		title = "Antigravity response"
	case "COMMAND_STATUS", "RUN_COMMAND":
		evType = model.EventCommandResult
		title = "Command (" + rec.Status + ")"
	case "CODE_ACTION", "VIEW_FILE", "WRITE_TO_FILE":
		evType = model.EventFileChange
		title = rec.Type
	case "ERROR":
		evType = model.EventError
		title = "Antigravity error"
	default:
		if strings.Contains(rec.Type, "TOOL") {
			evType = model.EventToolCall
			title = rec.Type
		} else {
			return model.Event{}, false
		}
	}

	if content == "" {
		return model.Event{}, false
	}

	return model.Event{
		ID:        deterministicEventID(model.ProviderAntigravity, sess.ID, lineNum, evType, title+content),
		SessionID: sess.ID,
		Agent:     model.ProviderAntigravity,
		Type:      evType,
		Title:     title,
		Content:   truncateText(content, 8192),
		Timestamp: ts,
		Provenance: model.Provenance{
			Source:     fmt.Sprintf("%s#L%d", sess.SourceFile, lineNum),
			Agent:      model.ProviderAntigravity,
			SessionID:  sess.ID,
			Timestamp:  ts,
			Confidence: model.ConfidenceObserved,
		},
	}, true
}

func unwrapUserRequest(content string) string {
	const openTag, closeTag = "<USER_REQUEST>", "</USER_REQUEST>"
	body, ok := strings.CutPrefix(strings.TrimLeft(content, " \t\r\n"), openTag)
	if !ok {
		return content
	}
	end := -1
	for offset := 0; ; {
		idx := strings.Index(body[offset:], closeTag)
		if idx < 0 {
			break
		}
		idx += offset
		rest := strings.TrimLeft(body[idx+len(closeTag):], " \t\r\n")
		if rest == "" || antigravityInjectedRe.MatchString(rest) {
			end = idx
		}
		offset = idx + len(closeTag)
	}
	if end < 0 {
		return content
	}
	return strings.TrimSpace(body[:end])
}

func (a *AntigravityAdapter) DiscoverMemory(projectRoot string) ([]model.MemoryEntry, error) {
	var paths []string
	if projectRoot != "" {
		paths = append(paths, collectRuleFiles(filepath.Join(projectRoot, ".agents"))...)
		paths = append(paths, collectRuleFiles(filepath.Join(projectRoot, ".agent", "rules"))...)
	}
	return readSafeMarkdownMemories(model.ProviderAntigravity, "workspace_rule", paths), nil
}
