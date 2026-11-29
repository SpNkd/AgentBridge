package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/security"
)

// Store manages the file-first ~/.agentbridge/ storage tree.
type Store struct {
	Home          string
	RedactSecrets bool
}

// NewStore initializes a Store rooted at home (~/.agentbridge).
func NewStore(home string, redact bool) *Store {
	return &Store{Home: filepath.Clean(home), RedactSecrets: redact}
}

// ProjectsDir returns ~/.agentbridge/projects.
func (s *Store) ProjectsDir() string {
	return filepath.Join(s.Home, "projects")
}

// GlobalDir returns ~/.agentbridge/global (strictly separated from project stores).
func (s *Store) GlobalDir() string {
	return filepath.Join(s.Home, "global")
}

// ProjectDir returns ~/.agentbridge/projects/<projectID>.
func (s *Store) ProjectDir(projectID string) string {
	return filepath.Join(s.ProjectsDir(), filepath.Base(projectID))
}

// EnsureBaseDirs creates the top-level ~/.agentbridge directories.
func (s *Store) EnsureBaseDirs() error {
	for _, dir := range []string{s.Home, s.ProjectsDir(), s.GlobalDir()} {
		if err := os.MkdirAll(dir, security.DirPerm); err != nil {
			return err
		}
	}
	return nil
}

// EnsureProjectLayout creates all required subdirectories and seed files for a project.
func (s *Store) EnsureProjectLayout(p model.Project) (model.Project, error) {
	if err := s.EnsureBaseDirs(); err != nil {
		return p, err
	}
	dir := s.ProjectDir(p.ID)
	lock, err := AcquireLock(filepath.Join(dir, ".project.lock"))
	if err != nil {
		return p, err
	}
	defer func() { _ = lock.Release() }()

	subdirs := []string{
		dir,
		filepath.Join(dir, "memory"),
		filepath.Join(dir, "decisions"),
		filepath.Join(dir, "sessions"),
		filepath.Join(dir, "checkpoints"),
	}
	for _, sub := range subdirs {
		if err := os.MkdirAll(sub, security.DirPerm); err != nil {
			return p, err
		}
	}

	existing, err := s.LoadProject(p.ID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return p, err
	}

	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.Version == 0 {
		p.Version = 1
	}
	if err := s.writeProjectJSON(p); err != nil {
		return p, err
	}

	seeds := map[string]string{
		"GOAL.md":    fmt.Sprintf("# Goal — %s\n\n_No goal recorded yet. Use `agentbridge mcp` (`set_goal`) or edit this file._\n", p.Name),
		"STATE.md":   fmt.Sprintf("# State — %s\n\n- Initialized: %s\n- Canonical Path: `%s`\n", p.Name, now.Format(time.RFC3339), p.CanonicalPath),
		"TASKS.md":   fmt.Sprintf("# Tasks — %s\n\n<!-- Format: - [ ] [id] Title (priority: high|medium|low) -->\n", p.Name),
		"HANDOFF.md": fmt.Sprintf("# Handoff — %s\n\n_No manual handoff created yet._\n", p.Name),
	}
	for name, content := range seeds {
		target := filepath.Join(dir, name)
		if _, statErr := os.Stat(target); errors.Is(statErr, os.ErrNotExist) {
			if err := AtomicWriteFile(target, []byte(content), security.FilePerm); err != nil {
				return p, err
			}
		}
	}
	eventsPath := filepath.Join(dir, "events.jsonl")
	if _, statErr := os.Stat(eventsPath); errors.Is(statErr, os.ErrNotExist) {
		if err := AtomicWriteFile(eventsPath, []byte{}, security.FilePerm); err != nil {
			return p, err
		}
	}
	return p, nil
}

func (s *Store) writeProjectJSON(p model.Project) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return AtomicWriteFile(filepath.Join(s.ProjectDir(p.ID), "project.json"), data, security.FilePerm)
}

// LoadProject reads project.json for projectID.
func (s *Store) LoadProject(projectID string) (model.Project, error) {
	var p model.Project
	data, err := os.ReadFile(filepath.Join(s.ProjectDir(projectID), "project.json"))
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, err
	}
	return p, nil
}

// UpdateProject updates project.json with lock protection and optimistic version checking.
func (s *Store) UpdateProject(p model.Project, expectedVersion int64) (model.Project, error) {
	dir := s.ProjectDir(p.ID)
	lock, err := AcquireLock(filepath.Join(dir, ".project.lock"))
	if err != nil {
		return p, err
	}
	defer func() { _ = lock.Release() }()

	current, err := s.LoadProject(p.ID)
	if err != nil {
		return p, err
	}
	if expectedVersion > 0 && current.Version != expectedVersion {
		return current, fmt.Errorf("%w: expected v%d, got v%d", ErrVersionConflict, expectedVersion, current.Version)
	}
	p.Version = current.Version + 1
	p.UpdatedAt = time.Now().UTC()
	if err := s.writeProjectJSON(p); err != nil {
		return p, err
	}
	return p, nil
}

// ListProjects returns all registered projects sorted by UpdatedAt descending.
func (s *Store) ListProjects() ([]model.Project, error) {
	entries, err := os.ReadDir(s.ProjectsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var projects []model.Project
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		p, err := s.LoadProject(entry.Name())
		if err != nil {
			continue
		}
		projects = append(projects, p)
	}
	sort.Slice(projects, func(i, j int) bool {
		return projects[i].UpdatedAt.After(projects[j].UpdatedAt)
	})
	return projects, nil
}

// ReadProjectFile reads a Markdown file inside the project directory.
func (s *Store) ReadProjectFile(projectID, relName string) (string, error) {
	clean := filepath.Clean(relName)
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", fmt.Errorf("invalid relative project path %q", relName)
	}
	data, err := os.ReadFile(filepath.Join(s.ProjectDir(projectID), clean))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// WriteProjectFile writes a Markdown file inside the project directory under lock with secret redaction.
func (s *Store) WriteProjectFile(projectID, relName, content string) error {
	clean := filepath.Clean(relName)
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return fmt.Errorf("invalid relative project path %q", relName)
	}
	if s.RedactSecrets {
		content, _ = security.RedactSecrets(content)
	}
	dir := s.ProjectDir(projectID)
	lock, err := AcquireLock(filepath.Join(dir, ".project.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return AtomicWriteFile(filepath.Join(dir, clean), []byte(content), security.FilePerm)
}

// ReadGlobalMemory reads global user memory files (only when explicitly requested).
func (s *Store) ReadGlobalMemory() ([]string, error) {
	entries, err := os.ReadDir(s.GlobalDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var items []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.GlobalDir(), e.Name()))
		if err != nil {
			continue
		}
		items = append(items, fmt.Sprintf("[%s]\n%s", e.Name(), strings.TrimSpace(string(data))))
	}
	return items, nil
}
