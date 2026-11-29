package index

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/security"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

// Watermark tracks incremental import progress for a single source file.
type Watermark struct {
	FilePath   string `json:"file_path"`
	ProjectID  string `json:"project_id"`
	Agent      string `json:"agent"`
	SessionID  string `json:"session_id"`
	ByteOffset int64  `json:"byte_offset"`
	LineCount  int64  `json:"line_count"`
	ModTimeNs  int64  `json:"mod_time_ns"`
	FileSize   int64  `json:"file_size"`
	UpdatedAt  string `json:"updated_at"`
}

// DB wraps the rebuildable SQLite FTS5 index at ~/.agentbridge/index.db.
type DB struct {
	Path string
	conn *sql.DB
}

// Open opens (or creates) the SQLite FTS5 index at dbPath.
func Open(dbPath string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), security.DirPerm); err != nil {
		return nil, err
	}
	conn, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db := &DB{Path: dbPath, conn: conn}
	if err := db.initSchema(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return db, nil
}

// Close closes the underlying SQLite connection.
func (db *DB) Close() error {
	if db == nil || db.conn == nil {
		return nil
	}
	return db.conn.Close()
}

func (db *DB) initSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS import_watermarks (
			file_path TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			agent TEXT NOT NULL,
			session_id TEXT NOT NULL,
			byte_offset INTEGER NOT NULL DEFAULT 0,
			line_count INTEGER NOT NULL DEFAULT 0,
			mod_time_ns INTEGER NOT NULL DEFAULT 0,
			file_size INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		);`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS fts_items USING fts5(
			project_id UNINDEXED,
			kind UNINDEXED,
			title,
			body,
			agent UNINDEXED,
			session_id UNINDEXED,
			timestamp UNINDEXED,
			source_path UNINDEXED
		);`,
		`CREATE TABLE IF NOT EXISTS project_revisions (
			project_id TEXT NOT NULL,
			revision TEXT NOT NULL,
			components_json TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY(project_id, revision)
		);`,
	}
	for _, stmt := range stmts {
		if _, err := db.conn.Exec(stmt); err != nil {
			return fmt.Errorf("init sqlite schema: %w", err)
		}
	}
	return nil
}

// SaveRevision stores a compact derived snapshot used to answer incremental
// context requests. The file-first project store remains authoritative.
func (db *DB) SaveRevision(projectID, revision string, components map[string]string) error {
	data, err := json.Marshal(components)
	if err != nil {
		return err
	}
	_, err = db.conn.Exec(`INSERT OR IGNORE INTO project_revisions(project_id, revision, components_json, created_at) VALUES(?, ?, ?, ?)`, projectID, revision, string(data), time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	_, err = db.conn.Exec(`DELETE FROM project_revisions WHERE project_id = ? AND revision NOT IN (SELECT revision FROM project_revisions WHERE project_id = ? ORDER BY created_at DESC LIMIT 100)`, projectID, projectID)
	return err
}

// LoadRevision returns a prior component snapshot, if it is still retained.
func (db *DB) LoadRevision(projectID, revision string) (map[string]string, bool, error) {
	var data string
	err := db.conn.QueryRow(`SELECT components_json FROM project_revisions WHERE project_id = ? AND revision = ?`, projectID, revision).Scan(&data)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var components map[string]string
	if err := json.Unmarshal([]byte(data), &components); err != nil {
		return nil, false, err
	}
	return components, true, nil
}

// ImportProgress reports importer watermark count and source bytes consumed.
func (db *DB) ImportProgress(projectID string) (int, int64, error) {
	var count int
	var bytes int64
	err := db.conn.QueryRow(`SELECT count(*), coalesce(sum(byte_offset), 0) FROM import_watermarks WHERE project_id = ?`, projectID).Scan(&count, &bytes)
	return count, bytes, err
}

// GetWatermark returns the stored watermark for filePath, or a zero Watermark if none exists.
func (db *DB) GetWatermark(filePath string) (Watermark, bool, error) {
	var w Watermark
	row := db.conn.QueryRow(
		`SELECT file_path, project_id, agent, session_id, byte_offset, line_count, mod_time_ns, file_size, updated_at
		 FROM import_watermarks WHERE file_path = ?`, filePath,
	)
	err := row.Scan(&w.FilePath, &w.ProjectID, &w.Agent, &w.SessionID, &w.ByteOffset, &w.LineCount, &w.ModTimeNs, &w.FileSize, &w.UpdatedAt)
	if err == sql.ErrNoRows {
		return Watermark{}, false, nil
	}
	if err != nil {
		return Watermark{}, false, err
	}
	return w, true, nil
}

// UpsertWatermark saves incremental import state for filePath.
func (db *DB) UpsertWatermark(w Watermark) error {
	if w.UpdatedAt == "" {
		w.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := db.conn.Exec(
		`INSERT INTO import_watermarks (file_path, project_id, agent, session_id, byte_offset, line_count, mod_time_ns, file_size, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(file_path) DO UPDATE SET
			project_id = excluded.project_id,
			agent = excluded.agent,
			session_id = excluded.session_id,
			byte_offset = excluded.byte_offset,
			line_count = excluded.line_count,
			mod_time_ns = excluded.mod_time_ns,
			file_size = excluded.file_size,
			updated_at = excluded.updated_at`,
		w.FilePath, w.ProjectID, w.Agent, w.SessionID, w.ByteOffset, w.LineCount, w.ModTimeNs, w.FileSize, w.UpdatedAt,
	)
	return err
}

// IndexEvents adds newly imported events to the FTS5 table.
func (db *DB) IndexEvents(projectID string, events []model.Event) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`INSERT INTO fts_items (project_id, kind, title, body, agent, session_id, timestamp, source_path) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, ev := range events {
		if _, err := stmt.Exec(projectID, string(ev.Type), ev.Title, ev.Content, string(ev.Agent), ev.SessionID, ev.Timestamp.UTC().Format(time.RFC3339), ev.Provenance.Source); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RebuildProject drops and rebuilds all FTS5 rows for projectID from the file-first store.
func (db *DB) RebuildProject(store *storage.Store, projectID string) (int, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM fts_items WHERE project_id = ?`, projectID); err != nil {
		return 0, err
	}

	stmt, err := tx.Prepare(`INSERT INTO fts_items (project_id, kind, title, body, agent, session_id, timestamp, source_path) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()

	count := 0
	events, err := store.ReadEvents(projectID, 0)
	if err == nil {
		for _, ev := range events {
			if _, err := stmt.Exec(projectID, string(ev.Type), ev.Title, ev.Content, string(ev.Agent), ev.SessionID, ev.Timestamp.UTC().Format(time.RFC3339), ev.Provenance.Source); err == nil {
				count++
			}
		}
	}

	memories, err := store.ListMemories(projectID)
	if err == nil {
		for _, m := range memories {
			if _, err := stmt.Exec(projectID, "memory", m.Title, m.Content, string(m.Provenance.Agent), m.Provenance.SessionID, m.Provenance.Timestamp.UTC().Format(time.RFC3339), m.FilePath); err == nil {
				count++
			}
		}
	}

	decisions, err := store.ListDecisions(projectID)
	if err == nil {
		for _, d := range decisions {
			if _, err := stmt.Exec(projectID, "decision", d.Title, d.Decision+"\n"+d.Rationale, string(d.Provenance.Agent), d.Provenance.SessionID, d.Provenance.Timestamp.UTC().Format(time.RFC3339), d.FilePath); err == nil {
				count++
			}
		}
	}

	for _, mdFile := range []string{"GOAL.md", "STATE.md", "TASKS.md", "HANDOFF.md"} {
		if content, err := store.ReadProjectFile(projectID, mdFile); err == nil && strings.TrimSpace(content) != "" {
			if _, err := stmt.Exec(projectID, strings.TrimSuffix(strings.ToLower(mdFile), ".md"), mdFile, content, "manual", "", time.Now().UTC().Format(time.RFC3339), filepath.Join(store.ProjectDir(projectID), mdFile)); err == nil {
				count++
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}

// Search performs a project-scoped FTS5 query.
func (db *DB) Search(projectID, query, kind string, limit int) ([]model.SearchHit, error) {
	if limit <= 0 {
		limit = 20
	}
	ftsQuery := sanitizeFTSQuery(query)
	if ftsQuery == "" {
		return nil, nil
	}

	sqlStr := `SELECT project_id, kind, title, snippet(fts_items, 3, '[', ']', '...', 24), agent, session_id, timestamp, source_path, bm25(fts_items)
	           FROM fts_items WHERE project_id = ? AND fts_items MATCH ?`
	args := []any{projectID, ftsQuery}
	if kind != "" {
		sqlStr += ` AND kind = ?`
		args = append(args, kind)
	}
	sqlStr += ` ORDER BY bm25(fts_items) LIMIT ?`
	args = append(args, limit)

	rows, err := db.conn.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var hits []model.SearchHit
	for rows.Next() {
		var h model.SearchHit
		if err := rows.Scan(&h.ProjectID, &h.Kind, &h.Title, &h.Snippet, &h.Agent, &h.SessionID, &h.Timestamp, &h.SourcePath, &h.Score); err == nil {
			hits = append(hits, h)
		}
	}
	return hits, rows.Err()
}

func sanitizeFTSQuery(q string) string {
	fields := strings.Fields(strings.TrimSpace(q))
	if len(fields) == 0 {
		return ""
	}
	var safe []string
	for _, f := range fields {
		clean := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r > 127 {
				return r
			}
			return -1
		}, f)
		if clean != "" {
			safe = append(safe, `"`+clean+`"`)
		}
	}
	return strings.Join(safe, " ")
}
