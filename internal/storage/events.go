package storage

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/security"
)

// AppendEvents appends deduplicated, secret-redacted events to events.jsonl
// and to the corresponding per-session JSONL file under sessions/.
func (s *Store) AppendEvents(projectID string, events []model.Event) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	dir := s.ProjectDir(projectID)
	lock, err := AcquireLock(filepath.Join(dir, ".events.lock"))
	if err != nil {
		return 0, err
	}
	defer func() { _ = lock.Release() }()

	eventsPath := filepath.Join(dir, "events.jsonl")
	existingEvents := loadExistingEvents(eventsPath)

	if err := os.MkdirAll(filepath.Join(dir, "sessions"), security.DirPerm); err != nil {
		return 0, err
	}

	ef, err := os.OpenFile(eventsPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, security.FilePerm)
	if err != nil {
		return 0, err
	}
	defer func() { _ = ef.Close() }()

	sessionFiles := map[string]*os.File{}
	defer func() {
		for _, sf := range sessionFiles {
			_ = sf.Close()
		}
	}()

	added := 0
	legacyMatches := map[string]bool{}
	for _, ev := range events {
		if ev.ID == "" {
			continue
		}
		ev.ProjectID = projectID
		if s.RedactSecrets {
			ev.Content, _ = security.RedactSecrets(ev.Content)
			ev.Title, _ = security.RedactSecrets(ev.Title)
		}
		if previous, ok := existingEvents[ev.ID]; ok {
			if sameEventPayload(previous, ev) {
				continue
			}
			// Older event IDs hash only the first 128 content bytes. Preserve
			// those IDs for compatibility, but version a genuine payload change
			// instead of silently discarding it as an apparent duplicate.
			ev.ID = changedPayloadEventID(ev.ID, ev)
			if previous, ok := existingEvents[ev.ID]; ok && sameEventPayload(previous, ev) {
				continue
			}
		}
		// OpenCode's old IDs depended on snapshot position. Match unchanged
		// legacy rows by payload once each while the importer migrates to stable
		// message/part IDs; genuinely new rows still get appended.
		if ev.Agent == model.ProviderOpenCode && ev.Metadata["opencode_part_key"] != "" {
			if legacyID := findLegacyOpenCodeMatch(existingEvents, legacyMatches, ev); legacyID != "" {
				legacyMatches[legacyID] = true
				continue
			}
		}
		existingEvents[ev.ID] = ev
		line, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		line = append(line, '\n')
		if _, err := ef.Write(line); err != nil {
			return added, err
		}

		if ev.SessionID != "" {
			key := string(ev.Agent) + "-" + sanitizeFilename(ev.SessionID)
			sf, ok := sessionFiles[key]
			if !ok {
				sp := filepath.Join(dir, "sessions", key+".jsonl")
				sf, err = os.OpenFile(sp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, security.FilePerm)
				if err == nil {
					sessionFiles[key] = sf
				}
			}
			if sf != nil {
				_, _ = sf.Write(line)
			}
		}
		added++
	}
	_ = ef.Sync()
	return added, nil
}

func findLegacyOpenCodeMatch(existing map[string]model.Event, used map[string]bool, incoming model.Event) string {
	for id, previous := range existing {
		if used[id] || previous.Agent != model.ProviderOpenCode || previous.SessionID != incoming.SessionID || previous.Metadata["opencode_part_key"] != "" {
			continue
		}
		if previous.Type == incoming.Type && previous.Title == incoming.Title && previous.Content == incoming.Content {
			return id
		}
	}
	return ""
}

func loadExistingEvents(path string) map[string]model.Event {
	events := map[string]model.Event{}
	f, err := os.Open(path)
	if err != nil {
		return events
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var event model.Event
		if json.Unmarshal(sc.Bytes(), &event) == nil && event.ID != "" {
			events[event.ID] = event
		}
	}
	return events
}

func sameEventPayload(a, b model.Event) bool {
	if a.Agent != b.Agent || a.SessionID != b.SessionID || a.Type != b.Type || a.Title != b.Title || a.Content != b.Content || len(a.Metadata) != len(b.Metadata) {
		return false
	}
	for key, value := range a.Metadata {
		if b.Metadata[key] != value {
			return false
		}
	}
	return true
}

func changedPayloadEventID(baseID string, event model.Event) string {
	payload, _ := json.Marshal(struct {
		BaseID   string              `json:"base_id"`
		Agent    model.AgentProvider `json:"agent"`
		Session  string              `json:"session_id"`
		Type     model.EventType     `json:"type"`
		Title    string              `json:"title"`
		Content  string              `json:"content"`
		Metadata map[string]string   `json:"metadata,omitempty"`
	}{baseID, event.Agent, event.SessionID, event.Type, event.Title, event.Content, event.Metadata})
	sum := sha256.Sum256(payload)
	return fmt.Sprintf("%s-v%s", baseID, hex.EncodeToString(sum[:8]))
}

// ReadEvents reads events from events.jsonl (up to limit most recent if limit > 0).
func (s *Store) ReadEvents(projectID string, limit int) ([]model.Event, error) {
	path := filepath.Join(s.ProjectDir(projectID), "events.jsonl")
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var all []model.Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var ev model.Event
		if json.Unmarshal(sc.Bytes(), &ev) == nil {
			all = append(all, ev)
		}
	}
	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, nil
}

// SaveSessionMeta persists normalized session metadata to sessions/<agent>-<id>.meta.json.
func (s *Store) SaveSessionMeta(projectID string, meta model.SessionMeta) error {
	meta.ProjectID = projectID
	if s.RedactSecrets {
		meta.FirstPrompt, _ = security.RedactSecrets(meta.FirstPrompt)
		meta.LatestPrompt, _ = security.RedactSecrets(meta.LatestPrompt)
		meta.Title, _ = security.RedactSecrets(meta.Title)
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	name := string(meta.Agent) + "-" + sanitizeFilename(meta.ID) + ".meta.json"
	return AtomicWriteFile(filepath.Join(s.ProjectDir(projectID), "sessions", name), data, security.FilePerm)
}

// ListSessions returns all imported session metadata for a project, newest first.
func (s *Store) ListSessions(projectID string) ([]model.SessionMeta, error) {
	dir := filepath.Join(s.ProjectDir(projectID), "sessions")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []model.SessionMeta
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".meta.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var m model.SessionMeta
		if json.Unmarshal(data, &m) == nil {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// ReadSessionEvents reads events from a specific session JSONL file.
func (s *Store) ReadSessionEvents(projectID string, agent model.AgentProvider, sessionID string, limit int) ([]model.Event, error) {
	name := string(agent) + "-" + sanitizeFilename(sessionID) + ".jsonl"
	path := filepath.Join(s.ProjectDir(projectID), "sessions", name)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var all []model.Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var ev model.Event
		if json.Unmarshal(sc.Bytes(), &ev) == nil {
			all = append(all, ev)
		}
	}
	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, nil
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}
