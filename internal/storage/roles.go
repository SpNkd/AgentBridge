package storage

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// RoleEntry describes an optional user-defined persona/role stored in ROLES.md.
// Roles are never bound to a specific harness: any harness session can adopt any role.
type RoleEntry struct {
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
}

// ReadRoles parses ## <Name> sections from ROLES.md in declaration order.
func (s *Store) ReadRoles(projectID string) ([]RoleEntry, error) {
	raw, err := s.ReadProjectFile(projectID, "ROLES.md")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var roles []RoleEntry
	var current *RoleEntry
	var body strings.Builder

	flush := func() {
		if current != nil {
			current.Instructions = strings.TrimSpace(body.String())
			roles = append(roles, *current)
			current = nil
			body.Reset()
		}
	}

	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			name := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if name != "" {
				current = &RoleEntry{Name: name}
			}
			continue
		}
		if current != nil {
			body.WriteString(line)
			body.WriteByte('\n')
		}
	}
	flush()
	return roles, nil
}

// FindRole returns a role matching name (case-insensitive) from ROLES.md.
func (s *Store) FindRole(projectID, name string) (RoleEntry, bool, error) {
	target := strings.TrimSpace(name)
	if target == "" {
		return RoleEntry{}, false, nil
	}
	roles, err := s.ReadRoles(projectID)
	if err != nil {
		return RoleEntry{}, false, err
	}
	for _, r := range roles {
		if strings.EqualFold(r.Name, target) {
			return r, true, nil
		}
	}
	return RoleEntry{}, false, nil
}

// UpsertRole creates or updates a role section in ROLES.md under lock.
func (s *Store) UpsertRole(projectID, name, instructions string) (RoleEntry, error) {
	name = strings.TrimSpace(s.redact(name))
	instructions = strings.TrimSpace(s.redact(instructions))
	if name == "" {
		return RoleEntry{}, fmt.Errorf("role name is required")
	}

	roles, err := s.ReadRoles(projectID)
	if err != nil {
		return RoleEntry{}, err
	}
	updated := false
	for i := range roles {
		if strings.EqualFold(roles[i].Name, name) {
			roles[i].Name = name
			roles[i].Instructions = instructions
			updated = true
			break
		}
	}
	if !updated {
		roles = append(roles, RoleEntry{Name: name, Instructions: instructions})
	}

	var b strings.Builder
	b.WriteString("# Roles\n\n")
	b.WriteString("_User-defined roles are harness-agnostic: any session in any agent can adopt a role._\n\n")
	for _, r := range roles {
		fmt.Fprintf(&b, "## %s\n%s\n\n", r.Name, r.Instructions)
	}
	if err := s.WriteProjectFile(projectID, "ROLES.md", b.String()); err != nil {
		return RoleEntry{}, err
	}
	return RoleEntry{Name: name, Instructions: instructions}, nil
}
