package syncer_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sergpolozov/agentbridge/internal/config"
	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
	"github.com/sergpolozov/agentbridge/internal/syncer"
	_ "modernc.org/sqlite"
)

func TestAutoSyncKeepsRevisionStableWhenInstructionsDoNotChange(t *testing.T) {
	root := t.TempDir()
	opencodeHome := filepath.Join(root, "opencode")
	if err := os.MkdirAll(opencodeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("# Project rules\nKeep shared context stable.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(opencodeHome, "opencode.db")
	opencodeDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = opencodeDB.Exec(`CREATE TABLE session_v2(id TEXT, directory TEXT, title TEXT, time_created INTEGER, time_updated INTEGER, project_id TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := opencodeDB.Close(); err != nil {
		t.Fatal(err)
	}

	store := storage.NewStore(filepath.Join(root, "agentbridge"), true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "stable-revision", Name: "stable", CanonicalPath: workspace})
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(filepath.Join(store.Home, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	cfg := config.Default()
	cfg.Providers.ClaudeHome = filepath.Join(root, "none-claude")
	cfg.Providers.CodexHome = filepath.Join(root, "none-codex")
	cfg.Providers.GeminiHome = filepath.Join(root, "none-gemini")
	cfg.Providers.AntigravityHome = filepath.Join(root, "none-antigravity")
	cfg.Providers.OpenCodeHome = opencodeHome

	first, err := ctxengine.BuildContextPack(cfg, store, idx, project, model.DetailStandard, false, true)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ctxengine.BuildContextPack(cfg, store, idx, project, model.DetailStandard, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != second.Revision {
		t.Fatalf("unchanged auto-sync moved revision: %s -> %s", first.Revision, second.Revision)
	}

	memoryDir := filepath.Join(store.ProjectDir(project.ID), "memory")
	if err := os.RemoveAll(memoryDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memoryDir, []byte("intentionally blocks memory writes"), 0o600); err != nil {
		t.Fatal(err)
	}
	stats, err := syncer.SyncProject(cfg, store, idx, project)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Warnings) == 0 {
		t.Fatal("expected project-instruction persistence failure to be reported")
	}
}

func TestOpenCodeSyncPreservesCumulativeSessionMetadata(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	openCodeHome := filepath.Join(root, "opencode")
	binDir := filepath.Join(root, "bin")
	for _, dir := range []string{workspace, openCodeHome, binDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fixture, err := os.ReadFile(filepath.Join("..", "adapters", "testdata", "opencode-v1-export.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture = []byte(strings.ReplaceAll(string(fixture), "/workspace/demo", workspace))
	fixturePath := filepath.Join(root, "export.json")
	if err := os.WriteFile(fixturePath, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(binDir, "opencode")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 1.18.18; exit 0; fi\nif [ \"$1\" = \"export\" ]; then cat '" + fixturePath + "'; exit 0; fi\nexit 2\n"
	if err := os.WriteFile(command, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	oldPath := os.Getenv("PATH")
	if err := os.Setenv("PATH", binDir+string(os.PathListSeparator)+oldPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Setenv("PATH", oldPath) })

	dbPath := filepath.Join(openCodeHome, "opencode.db")
	sourceDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = sourceDB.Exec(`CREATE TABLE session_v2(id TEXT, directory TEXT, title TEXT, time_created INTEGER, time_updated INTEGER, project_id TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	created, updated := int64(1795798000000), int64(1795798100000)
	_, err = sourceDB.Exec(`INSERT INTO session_v2 VALUES(?,?,?,?,?,?)`, "ses_fixture_01", workspace, "Fixture session", created, updated, "prj")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sourceDB.Close() }()

	store := storage.NewStore(filepath.Join(root, "agentbridge"), true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "opencode-meta", Name: "opencode-meta", CanonicalPath: workspace})
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(filepath.Join(store.Home, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	cfg := config.Default()
	cfg.Providers.ClaudeHome = filepath.Join(root, "none-claude")
	cfg.Providers.CodexHome = filepath.Join(root, "none-codex")
	cfg.Providers.GeminiHome = filepath.Join(root, "none-gemini")
	cfg.Providers.AntigravityHome = filepath.Join(root, "none-antigravity")
	cfg.Providers.OpenCodeHome = openCodeHome

	firstSync, err := syncer.SyncProject(cfg, store, idx, project)
	if err != nil {
		t.Fatal(err)
	}
	if firstSync.EventsImported != 4 {
		t.Fatalf("expected four initial events, got %+v", firstSync)
	}

	newMessage := fmt.Sprintf(`,{"info":{"id":"msg_followup","role":"user","time":{"created":%d}},"parts":[{"id":"p-followup","type":"text","text":"Continue from the imported OpenCode session"}]}`, updated+1000)
	updatedFixture := []byte(strings.TrimSuffix(strings.TrimSpace(string(fixture)), "]\n}") + newMessage + "]\n}")
	if err := os.WriteFile(fixturePath, updatedFixture, 0o600); err != nil {
		t.Fatal(err)
	}
	updated += 1000
	if _, err := sourceDB.Exec(`UPDATE session_v2 SET time_updated = ? WHERE id = ?`, updated, "ses_fixture_01"); err != nil {
		t.Fatal(err)
	}
	secondSync, err := syncer.SyncProject(cfg, store, idx, project)
	if err != nil {
		t.Fatal(err)
	}
	if secondSync.EventsImported != 1 {
		t.Fatalf("expected only the new event to append after snapshot dedupe, got %+v", secondSync)
	}
	metas, err := store.ListSessions(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 1 || metas[0].EventCount != 5 || metas[0].FirstPrompt != "Continue the shared task" || metas[0].LatestPrompt != "Continue from the imported OpenCode session" {
		t.Fatalf("incremental sync lost cumulative session metadata: %+v", metas)
	}
	thirdSync, err := syncer.SyncProject(cfg, store, idx, project)
	if err != nil {
		t.Fatal(err)
	}
	if thirdSync.EventsImported != 0 {
		t.Fatalf("unchanged OpenCode session imported events again: %+v", thirdSync)
	}
}
