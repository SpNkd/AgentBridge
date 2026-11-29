package iteration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sergpolozov/agentbridge/internal/adapters"
	"github.com/sergpolozov/agentbridge/internal/config"
	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
	"github.com/sergpolozov/agentbridge/internal/syncer"
)

// TestCrossHarnessContinuationAcceptance reproduces the acceptance sequence in
// an isolated environment: histories from three interchangeable harnesses
// (Antigravity, Claude Code, OpenCode) are imported, a crashed iteration update
// is recovered without checkpoint or handoff, and a new user requirement typed
// in one harness becomes the latest request visible to any other harness.
func TestCrossHarnessContinuationAcceptance(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	workspace := t.TempDir()
	project, err := store.EnsureProjectLayout(model.Project{ID: "acceptance-project", Name: "acceptance", CanonicalPath: workspace})
	if err != nil {
		t.Fatal(err)
	}
	db, err := index.Open(filepath.Join(home, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false

	// --- Harness 1: Antigravity transcript with an earlier user question. ---
	agyHome := filepath.Join(home, "agy-home")
	agyID := "8df4182e-86cd-4299-bb29-65c1b12dffe3"
	logsDir := filepath.Join(agyHome, "antigravity", "brain", agyID, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agyLines := []string{
		`{"step_index":0,"source":"user","type":"USER_INPUT","status":"done","created_at":"2026-11-28T09:00:00Z","content":"How should the work continue in Codex?"}`,
		`{"step_index":1,"source":"planner","type":"PLANNER_RESPONSE","status":"done","created_at":"2026-11-28T09:00:05Z","content":"Resume the shared task through AgentBridge."}`,
	}
	if err := os.WriteFile(filepath.Join(logsDir, "transcript_full.jsonl"), []byte(strings.Join(agyLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyHome, "antigravity", "agyhub_summaries_proto.pb"), []byte(agyID+" file://"+workspace+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// --- Harness 2: Claude Code session carrying the newest requirement. ---
	claudeHome := filepath.Join(home, "claude-home")
	claudeProj := filepath.Join(claudeHome, "projects", "-w-workspace")
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeSess := filepath.Join(claudeProj, "sess-accept.jsonl")
	claudeReq := "Preserve the signed webhook nonce across the retry boundary"
	claudeLines := []string{
		`{"type":"user","timestamp":"2026-11-29T10:00:00Z","sessionId":"sess-accept","cwd":"` + workspace + `","message":{"role":"user","content":"` + claudeReq + `"}}`,
		`{"type":"assistant","timestamp":"2026-11-29T10:00:05Z","sessionId":"sess-accept","message":{"role":"assistant","content":"Noted; keeping the nonce stable."}}`,
	}
	if err := os.WriteFile(claudeSess, []byte(strings.Join(claudeLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg.Providers.AntigravityHome = agyHome
	cfg.Providers.ClaudeHome = claudeHome
	cfg.Providers.CodexHome = filepath.Join(home, "none-codex")
	cfg.Providers.GeminiHome = filepath.Join(home, "none-gemini")
	cfg.Providers.OpenCodeHome = filepath.Join(home, "none-opencode")

	// Import Antigravity and Claude histories through the normal sync path.
	stats, err := syncer.SyncProject(cfg, store, db, project)
	if err != nil {
		t.Fatal(err)
	}
	if stats.SessionsMatched != 2 || stats.EventsImported != 4 {
		t.Fatalf("expected 2 matched sessions and 4 imported events, got %+v", stats)
	}

	// --- Harness 3: OpenCode export fixture with project-scoped discovery. ---
	fixture, err := os.ReadFile(filepath.Join("..", "adapters", "testdata", "opencode-v1-export.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture = []byte(strings.ReplaceAll(string(fixture), "/workspace/demo", workspace))
	fixture = []byte(strings.ReplaceAll(string(fixture), "Continue the shared task", "Kick off the shared AgentBridge task"))
	fixturePath := filepath.Join(home, "opencode-export.json")
	if err := os.WriteFile(fixturePath, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	commandPath := filepath.Join(home, "opencode")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 1.18.18; exit 0; fi\nif [ \"$1\" = \"export\" ]; then cat '" + fixturePath + "'; exit 0; fi\nexit 2\n"
	if err := os.WriteFile(commandPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ocAdapter := &adapters.OpenCodeAdapter{Command: commandPath}
	ocImported, err := ocAdapter.ImportIncremental(adapters.DiscoveredSession{ID: "ses_fixture_01", Agent: model.ProviderOpenCode, Workspace: workspace, SourceFile: "opencode:ses_fixture_01", UpdatedAt: time.UnixMilli(1795798100000).UTC()}, index.Watermark{})
	if err != nil {
		t.Fatal(err)
	}
	added, err := store.AppendEvents(project.ID, ocImported.Events)
	if err != nil || added == 0 {
		t.Fatalf("opencode events not appended: added=%d err=%v", added, err)
	}
	if err := db.IndexEvents(project.ID, ocImported.Events); err != nil {
		t.Fatal(err)
	}

	// Recovery without checkpoint or handoff: any harness sees the newest
	// genuine requirement from imported history alone.
	packA, err := ctxengine.BuildContextPack(cfg, store, db, project, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if packA.LatestUserRequest != claudeReq {
		t.Fatalf("expected newest cross-harness requirement %q, got %q", claudeReq, packA.LatestUserRequest)
	}
	if joined := strings.Join(packA.Contradictions, " "); !strings.Contains(joined, "No manual HANDOFF.md") {
		t.Fatalf("expected no-handoff recovery notice, got %v", packA.Contradictions)
	}

	// The earlier Antigravity question stays searchable with provenance.
	hits, err := db.Search(project.ID, "Codex", string(model.EventUserMessage), 10)
	if err != nil {
		t.Fatal(err)
	}
	foundAntigravity := false
	for _, h := range hits {
		if h.Agent == model.ProviderAntigravity && strings.Contains(h.Snippet+h.Title, "continue in") {
			foundAntigravity = true
		}
	}
	if !foundAntigravity {
		t.Fatalf("expected antigravity user question with provenance, got %+v", hits)
	}

	// The same task is grounded through an iteration finish.
	if err := store.WriteProjectFile(project.ID, "GOAL.md", "# Goal\nValidate cross-harness continuation acceptance.\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertTask(project.ID, model.TaskItem{ID: "t-acceptance", Title: "Validate cross-harness continuation acceptance", Status: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	delta := Delta{Completed: []string{"Imported OpenCode, Claude, and Antigravity histories."}, Decisions: []string{"Harnesses remain interchangeable peers."}, Remaining: []string{"Verify user-driven transitions across harnesses."}, TaskID: "t-acceptance", TaskStatus: "in_progress"}
	if _, err := Finish(cfg, store, db, project, delta); err != nil {
		t.Fatal(err)
	}

	// --- Crash mid-iteration: a journal is left behind. ---
	type journalFile struct {
		Path string `json:"path"`
		Data []byte `json:"data"`
	}
	type journal struct {
		ID    string        `json:"id"`
		Files []journalFile `json:"files"`
	}
	tx := journal{ID: "crash-iteration", Files: []journalFile{
		{Path: "STATE.md", Data: []byte("# State\n\n- Interrupted update recovered from crash journal.\n")},
		{Path: "TASKS.md", Data: []byte("# Tasks\n\n- [~] [t-acceptance] Validate cross-harness continuation acceptance\n")},
	}}
	txData, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(store.ProjectDir(project.ID), ".transactions", "crash-iteration.json")
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath, txData, 0o600); err != nil {
		t.Fatal(err)
	}
	packB, err := ctxengine.BuildContextPack(cfg, store, db, project, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(packB.Contradictions, " "); !strings.Contains(joined, "Recovered 1 interrupted state update") {
		t.Fatalf("expected crash-recovery notice, got %v", packB.Contradictions)
	}
	if !strings.Contains(packB.ActualState, "Interrupted update recovered") {
		t.Fatalf("expected recovered state, got %q", packB.ActualState)
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("expected journal removal after replay, got %v", err)
	}

	// --- User-driven transition: a new requirement typed in the Claude harness. ---
	newReq := "Ship the webhook fix behind the retry flag"
	if err := os.WriteFile(claudeSess, append([]byte(strings.Join(claudeLines, "\n")+"\n"),
		[]byte(`{"type":"user","timestamp":"2026-11-29T11:30:00Z","sessionId":"sess-accept","cwd":"`+workspace+`","message":{"role":"user","content":"`+newReq+`"}}`+"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	stats2, err := syncer.SyncProject(cfg, store, db, project)
	if err != nil {
		t.Fatal(err)
	}
	if stats2.EventsImported != 1 {
		t.Fatalf("expected incremental import of exactly 1 event, got %+v", stats2)
	}

	deltaPack, err := ctxengine.BuildContextPackSince(cfg, store, db, project, model.DetailStandard, false, false, 0, packB.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if deltaPack.NoChanges || !strings.Contains(strings.Join(deltaPack.Changes, ","), "sessions") {
		t.Fatalf("expected sessions delta after user-driven transition, got %+v", deltaPack)
	}
	if deltaPack.LatestUserRequest != newReq {
		t.Fatalf("expected new requirement %q in delta, got %q", newReq, deltaPack.LatestUserRequest)
	}

	// Incremental stability: an unchanged sync keeps the revision.
	stats3, err := syncer.SyncProject(cfg, store, db, project)
	if err != nil {
		t.Fatal(err)
	}
	if stats3.EventsImported != 0 {
		t.Fatalf("expected no re-import after watermark advance, got %+v", stats3)
	}
	finalPack, err := ctxengine.BuildContextPackSince(cfg, store, db, project, model.DetailStandard, false, false, 0, deltaPack.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if !finalPack.NoChanges {
		t.Fatalf("expected compact no_changes envelope, got %+v", finalPack)
	}
}
