package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/security"
)

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "entry"
	}
	return res
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func (s *Store) redact(text string) string {
	if !s.RedactSecrets {
		return text
	}
	out, _ := security.RedactSecrets(text)
	return out
}

// SaveMemory writes a memory entry as a human-readable Markdown file with provenance frontmatter.
func (s *Store) SaveMemory(projectID string, m model.MemoryEntry) (model.MemoryEntry, error) {
	if m.ID == "" {
		m.ID = "mem-" + shortHash(m.Title+m.Content+m.Provenance.Timestamp.Format(time.RFC3339Nano))
	}
	if m.Provenance.Timestamp.IsZero() {
		m.Provenance.Timestamp = time.Now().UTC()
	}
	if m.Provenance.Confidence == "" {
		m.Provenance.Confidence = model.ConfidenceObserved
	}
	if m.Category == "" {
		m.Category = "note"
	}
	title := s.redact(m.Title)
	content := s.redact(m.Content)
	m.Title = title
	m.Content = content

	filename := fmt.Sprintf("%s-%s.md", slugify(title), shortHash(m.ID))
	rel := filepath.Join("memory", filename)
	m.FilePath = filepath.Join(s.ProjectDir(projectID), rel)

	var md strings.Builder
	md.WriteString("---\n")
	fmt.Fprintf(&md, "id: %s\n", m.ID)
	fmt.Fprintf(&md, "category: %s\n", m.Category)
	fmt.Fprintf(&md, "source: %s\n", m.Provenance.Source)
	fmt.Fprintf(&md, "agent: %s\n", m.Provenance.Agent)
	if m.Provenance.SessionID != "" {
		fmt.Fprintf(&md, "session_id: %s\n", m.Provenance.SessionID)
	}
	fmt.Fprintf(&md, "timestamp: %s\n", m.Provenance.Timestamp.UTC().Format(time.RFC3339))
	fmt.Fprintf(&md, "confidence: %s\n", m.Provenance.Confidence)
	if len(m.Tags) > 0 {
		fmt.Fprintf(&md, "tags: [%s]\n", strings.Join(m.Tags, ", "))
	}
	md.WriteString("---\n\n")
	fmt.Fprintf(&md, "# %s\n\n%s\n", title, content)

	if err := s.WriteProjectFile(projectID, rel, md.String()); err != nil {
		return m, err
	}
	return m, nil
}

// ListMemories reads all memory Markdown files for a project.
func (s *Store) ListMemories(projectID string) ([]model.MemoryEntry, error) {
	dir := filepath.Join(s.ProjectDir(projectID), "memory")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []model.MemoryEntry
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		out = append(out, parseMemoryMarkdown(full, string(data)))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Provenance.Timestamp.After(out[j].Provenance.Timestamp)
	})
	return out, nil
}

func parseMemoryMarkdown(path, raw string) model.MemoryEntry {
	m := model.MemoryEntry{
		ID:       strings.TrimSuffix(filepath.Base(path), ".md"),
		FilePath: path,
		Category: "note",
		Provenance: model.Provenance{
			Source:     filepath.Base(path),
			Agent:      model.ProviderManual,
			Confidence: model.ConfidenceObserved,
		},
	}
	body := raw
	if strings.HasPrefix(raw, "---\n") {
		if end := strings.Index(raw[4:], "\n---\n"); end >= 0 {
			fm := raw[4 : 4+end]
			body = strings.TrimSpace(raw[4+end+5:])
			for _, line := range strings.Split(fm, "\n") {
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				k = strings.TrimSpace(k)
				v = strings.TrimSpace(v)
				switch k {
				case "id":
					m.ID = v
				case "category":
					m.Category = v
				case "source":
					m.Provenance.Source = v
				case "agent":
					m.Provenance.Agent = model.AgentProvider(v)
				case "session_id":
					m.Provenance.SessionID = v
				case "confidence":
					m.Provenance.Confidence = model.Confidence(v)
				case "timestamp":
					if t, err := time.Parse(time.RFC3339, v); err == nil {
						m.Provenance.Timestamp = t
					}
				}
			}
		}
	}
	lines := strings.SplitN(body, "\n", 2)
	if len(lines) > 0 && strings.HasPrefix(lines[0], "# ") {
		m.Title = strings.TrimSpace(strings.TrimPrefix(lines[0], "# "))
		if len(lines) > 1 {
			m.Content = strings.TrimSpace(lines[1])
		}
	} else {
		m.Title = filepath.Base(path)
		m.Content = strings.TrimSpace(body)
	}
	return m
}

// SaveDecision writes an architectural/engineering decision into decisions/*.md.
func (s *Store) SaveDecision(projectID string, d model.Decision) (model.Decision, error) {
	if d.ID == "" {
		d.ID = "dec-" + shortHash(d.Title+d.Decision+time.Now().UTC().Format(time.RFC3339Nano))
	}
	if d.Status == "" {
		d.Status = "accepted"
	}
	if d.Provenance.Timestamp.IsZero() {
		d.Provenance.Timestamp = time.Now().UTC()
	}
	if d.Provenance.Confidence == "" {
		d.Provenance.Confidence = model.ConfidenceConfirmed
	}
	d.Title = s.redact(d.Title)
	d.Context = s.redact(d.Context)
	d.Decision = s.redact(d.Decision)
	d.Rationale = s.redact(d.Rationale)

	filename := fmt.Sprintf("%s-%s.md", slugify(d.Title), shortHash(d.ID))
	rel := filepath.Join("decisions", filename)
	d.FilePath = filepath.Join(s.ProjectDir(projectID), rel)

	var md strings.Builder
	md.WriteString("---\n")
	fmt.Fprintf(&md, "id: %s\n", d.ID)
	fmt.Fprintf(&md, "status: %s\n", d.Status)
	fmt.Fprintf(&md, "source: %s\n", d.Provenance.Source)
	fmt.Fprintf(&md, "agent: %s\n", d.Provenance.Agent)
	if d.Provenance.SessionID != "" {
		fmt.Fprintf(&md, "session_id: %s\n", d.Provenance.SessionID)
	}
	fmt.Fprintf(&md, "timestamp: %s\n", d.Provenance.Timestamp.UTC().Format(time.RFC3339))
	fmt.Fprintf(&md, "confidence: %s\n", d.Provenance.Confidence)
	md.WriteString("---\n\n")
	fmt.Fprintf(&md, "# Decision: %s\n\n", d.Title)
	if d.Context != "" {
		fmt.Fprintf(&md, "## Context\n%s\n\n", d.Context)
	}
	fmt.Fprintf(&md, "## Decision\n%s\n\n", d.Decision)
	if d.Rationale != "" {
		fmt.Fprintf(&md, "## Rationale\n%s\n", d.Rationale)
	}
	if err := s.WriteProjectFile(projectID, rel, md.String()); err != nil {
		return d, err
	}
	return d, nil
}

// ListDecisions reads all decision Markdown files for a project.
func (s *Store) ListDecisions(projectID string) ([]model.Decision, error) {
	dir := filepath.Join(s.ProjectDir(projectID), "decisions")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []model.Decision
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		m := parseMemoryMarkdown(full, string(data))
		dec := model.Decision{
			ID:         m.ID,
			Title:      strings.TrimPrefix(m.Title, "Decision: "),
			Status:     "accepted",
			Decision:   m.Content,
			FilePath:   full,
			Provenance: m.Provenance,
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "status:") {
				dec.Status = strings.TrimSpace(strings.TrimPrefix(line, "status:"))
				break
			}
		}
		out = append(out, dec)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Provenance.Timestamp.After(out[j].Provenance.Timestamp)
	})
	return out, nil
}

var taskLineRe = regexp.MustCompile(`^- \[([ xX~])\] (?:\[([^\]]+)\] )?(.+)$`)
var taskRoleRe = regexp.MustCompile(`\s*\(role:\s*([^)]+)\)\s*`)

// ListTasks parses TASKS.md into structured TaskItem entries.
func (s *Store) ListTasks(projectID string) ([]model.TaskItem, error) {
	raw, err := s.ReadProjectFile(projectID, "TASKS.md")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var tasks []model.TaskItem
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		m := taskLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		status := "open"
		switch m[1] {
		case "x", "X":
			status = "done"
		case "~":
			status = "in_progress"
		}
		id := m[2]
		title := strings.TrimSpace(m[3])
		var role string
		if rm := taskRoleRe.FindStringSubmatch(title); rm != nil {
			role = strings.TrimSpace(rm[1])
		}
		if id == "" {
			id = "t-" + shortHash(title)
		}
		tasks = append(tasks, model.TaskItem{
			ID:     id,
			Title:  title,
			Status: status,
			Role:   role,
		})
	}
	return tasks, nil
}

// UpsertTask adds or updates a task in TASKS.md under lock.
func (s *Store) UpsertTask(projectID string, item model.TaskItem) (model.TaskItem, error) {
	if item.ID == "" {
		item.ID = "t-" + shortHash(item.Title)
	}
	if item.Status == "" {
		item.Status = "open"
	}
	item.Title = s.redact(item.Title)

	raw, err := s.ReadProjectFile(projectID, "TASKS.md")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return item, err
	}
	if raw == "" {
		raw = "# Tasks\n\n"
	}
	box := " "
	switch item.Status {
	case "done":
		box = "x"
	case "in_progress":
		box = "~"
	}
	newLine := fmt.Sprintf("- [%s] [%s] %s", box, item.ID, item.Title)
	if item.Priority != "" {
		newLine += fmt.Sprintf(" (priority: %s)", item.Priority)
	}
	if item.Role != "" {
		newLine += fmt.Sprintf(" (role: %s)", s.redact(item.Role))
	}

	lines := strings.Split(raw, "\n")
	replaced := false
	for i, line := range lines {
		if strings.Contains(line, "["+item.ID+"]") {
			lines[i] = newLine
			replaced = true
			break
		}
	}
	if !replaced {
		if len(lines) > 0 && lines[len(lines)-1] != "" {
			lines = append(lines, newLine)
		} else {
			lines = append(lines, newLine)
		}
	}
	out := strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	return item, s.WriteProjectFile(projectID, "TASKS.md", out)
}

// SaveCheckpoint writes a snapshot to checkpoints/<ts>-<id>.md.
func (s *Store) SaveCheckpoint(projectID, title, summary string, prov model.Provenance) (string, error) {
	if prov.Timestamp.IsZero() {
		prov.Timestamp = time.Now().UTC()
	}
	id := "chk-" + shortHash(title+prov.Timestamp.Format(time.RFC3339Nano))
	filename := fmt.Sprintf("%s-%s.md", prov.Timestamp.UTC().Format("20060102-150405"), id)
	rel := filepath.Join("checkpoints", filename)

	var md strings.Builder
	md.WriteString("---\n")
	fmt.Fprintf(&md, "id: %s\n", id)
	fmt.Fprintf(&md, "agent: %s\n", prov.Agent)
	fmt.Fprintf(&md, "source: %s\n", prov.Source)
	fmt.Fprintf(&md, "timestamp: %s\n", prov.Timestamp.UTC().Format(time.RFC3339))
	fmt.Fprintf(&md, "confidence: %s\n", prov.Confidence)
	md.WriteString("---\n\n")
	fmt.Fprintf(&md, "# Checkpoint: %s\n\n%s\n", s.redact(title), s.redact(summary))

	if err := s.WriteProjectFile(projectID, rel, md.String()); err != nil {
		return "", err
	}
	return filepath.Join(s.ProjectDir(projectID), rel), nil
}
