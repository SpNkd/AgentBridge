package adapters

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/resolver"
	"github.com/sergpolozov/agentbridge/internal/security"
)

// OpenCodeAdapter imports only sessions whose directory is within the active
// project. It uses SQLite read-only for project-scoped discovery, then OpenCode's
// export command as the documented transcript interface.
type OpenCodeAdapter struct {
	CustomHome string
	Command    string
}

func (a *OpenCodeAdapter) Name() model.AgentProvider { return model.ProviderOpenCode }
func (a *OpenCodeAdapter) DisplayName() string       { return "OpenCode" }

func (a *OpenCodeAdapter) Home() string {
	if a.CustomHome != "" {
		return a.CustomHome
	}
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return filepath.Join(v, "opencode")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", "opencode")
	}
	return ""
}

func (a *OpenCodeAdapter) ScanTargets() []ScanTarget {
	home := a.Home()
	_, err := os.Stat(home)
	return []ScanTarget{{Provider: a.Name(), Path: home, EnvVar: "XDG_DATA_HOME", Exists: err == nil}}
}

func (a *OpenCodeAdapter) databasePath() (string, error) {
	if a.CustomHome != "" {
		return filepath.Join(a.CustomHome, "opencode.db"), nil
	}
	if path := os.Getenv("OPENCODE_DB"); path != "" {
		if !filepath.IsAbs(path) {
			path = filepath.Join(a.Home(), path)
		}
		return path, nil
	}
	cmd := exec.Command(a.command(), "db", "path")
	cmd.Env = os.Environ()
	if out, err := cmd.Output(); err == nil && strings.TrimSpace(string(out)) != "" {
		return strings.TrimSpace(string(out)), nil
	}
	path := filepath.Join(a.Home(), "opencode.db")
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("OpenCode database not found (checked `opencode db path` and %s)", path)
}

func (a *OpenCodeAdapter) command() string {
	if a.Command != "" {
		return a.Command
	}
	return "opencode"
}

func (a *OpenCodeAdapter) DiscoverSessions() ([]DiscoveredSession, error) {
	return nil, nil // project-scoped discovery is performed by DiscoverProjectSessions.
}

// DiscoverProjectSessions uses a read-only SQLite connection and restricts the
// query to the project's canonical root, worktrees, and explicit aliases.
func (a *OpenCodeAdapter) DiscoverProjectSessions(project model.Project) ([]DiscoveredSession, error) {
	path, err := a.databasePath()
	if err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(path) + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("open OpenCode database read-only: %w", err)
	}

	tables := []string{"session_v2", "session"}
	var sessions []DiscoveredSession
	seen := map[string]bool{}
	for _, table := range tables {
		var exists int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&exists); err != nil {
			return nil, err
		}
		if exists == 0 {
			continue
		}
		query := `SELECT id, directory, title, time_created, time_updated FROM ` + table + ` WHERE `
		args := []any{}
		roots := append([]string{project.CanonicalPath}, project.Worktrees...)
		roots = append(roots, project.Aliases...)
		for i := 0; i < len(roots); i++ {
			if canonical := resolver.Canonicalize(roots[i]); canonical != roots[i] {
				roots = append(roots, canonical)
			}
		}
		clauses := []string{}
		for _, root := range roots {
			if root == "" {
				continue
			}
			clauses = append(clauses, `(directory = ? OR substr(directory, 1, length(?) + 1) = ? || '/')`)
			args = append(args, root, root, root)
		}
		if len(clauses) == 0 {
			continue
		}
		query += strings.Join(clauses, " OR ") + ` ORDER BY time_updated DESC`
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("query OpenCode %s sessions: %w", table, err)
		} // Schema version may not have this table shape.
		for rows.Next() {
			var id, directory, title string
			var created, updated int64
			if err := rows.Scan(&id, &directory, &title, &created, &updated); err != nil {
				continue
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			directory = resolver.Canonicalize(directory)
			if !resolver.MatchesProject(project, directory, resolver.DetectGit(directory)) {
				continue
			}
			sessions = append(sessions, DiscoveredSession{ID: id, Agent: a.Name(), Workspace: directory,
				SourceFile: "opencode:" + id, Title: title, StartedAt: time.UnixMilli(created).UTC(), UpdatedAt: time.UnixMilli(updated).UTC()})
		}
		_ = rows.Close()
	}
	return sessions, nil
}

func (a *OpenCodeAdapter) ImportIncremental(sess DiscoveredSession, wm index.Watermark) (ImportResult, error) {
	updated := strconv.FormatInt(sess.UpdatedAt.UnixMilli(), 10)
	meta := model.SessionMeta{ID: sess.ID, Agent: a.Name(), SourceFile: sess.SourceFile, Workspace: sess.Workspace,
		Title: sess.Title, StartedAt: sess.StartedAt, UpdatedAt: sess.UpdatedAt, ImportedAt: time.Now().UTC()}
	if wm.ByteOffset > 0 && wm.UpdatedAt == updated {
		return ImportResult{Meta: meta, NewWatermark: wm}, nil
	}
	exported, data, err := a.exportSession(sess)
	if err != nil {
		return ImportResult{}, err
	}
	if exported.Info.ID != "" && exported.Info.ID != sess.ID {
		return ImportResult{}, fmt.Errorf("OpenCode export returned session %q, expected %q", exported.Info.ID, sess.ID)
	}
	exportedDirectory := exported.Info.directory()
	if exportedDirectory != "" && !resolver.MatchesProject(model.Project{CanonicalPath: sess.Workspace}, resolver.Canonicalize(exportedDirectory), resolver.DetectGit(exportedDirectory)) {
		return ImportResult{}, fmt.Errorf("OpenCode export directory is outside the bound project")
	}
	all := exported.events(a.Name())
	// Export is a snapshot: an unfinished assistant/tool part may change while
	// the session timestamp advances without adding a new event. Return the full
	// snapshot on change; the event store deduplicates unchanged IDs.
	newEvents := all
	for i := range newEvents {
		newEvents[i].ProjectID = wm.ProjectID
	}
	meta.Model = exported.Info.modelName()
	meta.Usage = exported.Info.usage()
	meta.EventCount = len(all)
	if exported.Info.created() != 0 {
		meta.StartedAt = time.UnixMilli(exported.Info.created()).UTC()
	}
	if exported.Info.updated() != 0 {
		meta.UpdatedAt = time.UnixMilli(exported.Info.updated()).UTC()
	}
	newWM := index.Watermark{FilePath: sess.SourceFile, ProjectID: wm.ProjectID, Agent: string(a.Name()), SessionID: sess.ID,
		ByteOffset: int64(len(data)), LineCount: int64(len(all)), ModTimeNs: sess.UpdatedAt.UnixMilli(), FileSize: int64(len(data)), UpdatedAt: updated}
	return ImportResult{Meta: meta, Events: newEvents, NewWatermark: newWM}, nil
}

func (a *OpenCodeAdapter) exportSession(sess DiscoveredSession) (openCodeExport, []byte, error) {
	file, err := os.CreateTemp("", "agentbridge-opencode-export-*.json")
	if err != nil {
		return openCodeExport{}, nil, err
	}
	path := file.Name()
	_ = file.Close()
	defer func() { _ = os.Remove(path) }()
	cmd := exec.Command(a.command(), a.exportArgs(sess.ID)...)
	cmd.Dir = sess.Workspace
	outFile, err := os.Create(path)
	if err != nil {
		return openCodeExport{}, nil, err
	}
	cmd.Stdout = outFile
	cmd.Stderr = io.Discard
	runErr := cmd.Run()
	closeErr := outFile.Close()
	if runErr == nil && closeErr == nil {
		data, err := os.ReadFile(path)
		if err != nil {
			return openCodeExport{}, nil, err
		}
		var exported openCodeExport
		if err := json.Unmarshal(data, &exported); err != nil {
			return openCodeExport{}, nil, fmt.Errorf("parse OpenCode export: %w", err)
		}
		return exported, data, nil
	}
	// OpenCode 1.18 can create V2 sessions in session_v2/session_message/
	// session_part while its documented export command only sees the legacy
	// session table. Read that native format directly, strictly read-only.
	exported, data, nativeErr := a.readNativeV2Session(sess)
	if nativeErr == nil {
		return exported, data, nil
	}
	if runErr != nil {
		return openCodeExport{}, nil, fmt.Errorf("OpenCode session export failed: %w (native V2 fallback: %v)", runErr, nativeErr)
	}
	return openCodeExport{}, nil, closeErr
}

func (a *OpenCodeAdapter) exportArgs(sessionID string) []string {
	verCmd := exec.Command(a.command(), "--version")
	out, _ := verCmd.Output()
	version := strings.TrimSpace(string(out))
	if strings.HasPrefix(version, "2.") {
		return []string{"session", "export", sessionID}
	}
	return []string{"export", sessionID}
}

func (a *OpenCodeAdapter) DiscoverMemory(projectRoot string) ([]model.MemoryEntry, error) {
	paths := []string{"AGENTS.md", filepath.Join(".opencode", "AGENTS.md"), "CLAUDE.md"}
	var out []model.MemoryEntry
	for _, rel := range paths {
		path := filepath.Join(projectRoot, rel)
		info, statErr := os.Stat(path)
		if os.IsNotExist(statErr) {
			continue
		}
		if statErr != nil {
			return out, statErr
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return out, err
		}
		text := string(data)
		if strings.TrimSpace(text) == "" {
			continue
		}
		text, _ = security.RedactSecrets(text)
		out = append(out, model.MemoryEntry{ID: "opencode-instructions-" + filepath.ToSlash(rel), Title: "OpenCode instructions: " + rel,
			Category: "project_instruction", Content: text, Provenance: model.Provenance{Source: path, Agent: a.Name(), Timestamp: info.ModTime().UTC(), Confidence: model.ConfidenceObserved}})
	}
	return out, nil
}
