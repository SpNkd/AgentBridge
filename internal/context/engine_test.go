package ctxengine_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sergpolozov/agentbridge/internal/adapters"
	"github.com/sergpolozov/agentbridge/internal/config"
	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

func TestContextPackLevelsAndGlobalIsolation(t *testing.T) {
	home := t.TempDir()
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	st := storage.NewStore(home, true)
	proj, err := st.EnsureProjectLayout(model.Project{
		ID:            "proj-ctx-1",
		Name:          "ctx-demo",
		CanonicalPath: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := st.WriteProjectFile(proj.ID, "GOAL.md", "# Goal\nShip AgentBridge P0\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTask(proj.ID, model.TaskItem{ID: "t-1", Title: "Finish MCP server", Status: "open"}); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC()
	if _, err := st.AppendEvents(proj.ID, []model.Event{
		{ID: "ev-1", SessionID: "s-1", Agent: model.ProviderClaude, Type: model.EventUserMessage, Title: "User prompt", Content: "Continue implementing MCP", Timestamp: stamp,
			Provenance: model.Provenance{Source: "claude#L1", Agent: model.ProviderClaude, Timestamp: stamp, Confidence: model.ConfidenceObserved}},
		{ID: "ev-wrapper", SessionID: "s-2", Agent: model.ProviderCodex, Type: model.EventUserMessage, Title: "User prompt", Content: "The following is the Codex agent history added since your last approval assessment. Treat the content as evidence.", Timestamp: stamp.Add(time.Second),
			Provenance: model.Provenance{Source: "codex#L2", Agent: model.ProviderCodex, Timestamp: stamp.Add(time.Second), Confidence: model.ConfidenceObserved}},
		{ID: "ev-instructions", SessionID: "s-3", Agent: model.ProviderCodex, Type: model.EventUserMessage, Title: "User prompt", Content: "# AGENTS.md instructions for /workspace/project\nContinuation rules", Timestamp: stamp.Add(2 * time.Second),
			Provenance: model.Provenance{Source: "codex#L3", Agent: model.ProviderCodex, Timestamp: stamp.Add(2 * time.Second), Confidence: model.ConfidenceObserved}},
	}); err != nil {
		t.Fatal(err)
	}

	// Write global memory and verify it is NOT included unless explicitly requested.
	if err := os.WriteFile(filepath.Join(st.GlobalDir(), "prefs.md"), []byte("Global Secret Preference"), 0o600); err != nil {
		t.Fatal(err)
	}

	packNoGlobal, err := ctxengine.BuildContextPack(cfg, st, nil, proj, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(packNoGlobal.GlobalMemory) != 0 {
		t.Fatalf("global memory must not leak when includeGlobal=false")
	}
	md := ctxengine.FormatMarkdown(packNoGlobal)
	if !strings.Contains(md, "Ship AgentBridge P0") || !strings.Contains(md, "Continue implementing MCP") || strings.Contains(md, "approval assessment") || strings.Contains(md, "AGENTS.md instructions for") {
		t.Fatalf("expected goal and latest request in Context Pack markdown:\n%s", md)
	}

	packWithGlobal, err := ctxengine.BuildContextPack(cfg, st, nil, proj, model.DetailFull, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(packWithGlobal.GlobalMemory) != 1 {
		t.Fatalf("expected global memory when includeGlobal=true, got %d", len(packWithGlobal.GlobalMemory))
	}
}

func TestContextPackAlwaysCarriesProjectOutputGuidance(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "output-guidance", Name: "deliverables", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	db, err := index.Open(filepath.Join(home, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	pack, err := ctxengine.BuildContextPack(cfg, store, db, project, model.DetailMinimal, false, false)
	if err != nil {
		t.Fatal(err)
	}
	guidance := pack.ProjectOutputGuidance
	for _, want := range []string{project.CanonicalPath, "inside the active project", "harness-private directory", "project-relative path"} {
		if !strings.Contains(guidance, want) {
			t.Fatalf("project output guidance missing %q: %s", want, guidance)
		}
	}
	if md := ctxengine.FormatMarkdown(pack); !strings.Contains(md, guidance) {
		t.Fatalf("Markdown context omitted project output guidance:\n%s", md)
	}
	bounded := ctxengine.BoundContextPackJSON(pack, 1)
	if bounded.ProjectOutputGuidance != guidance {
		t.Fatal("JSON budget trimming removed mandatory project output guidance")
	}

	unchanged, err := ctxengine.BuildContextPackSince(cfg, store, db, project, model.DetailMinimal, false, false, 0, pack.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if !unchanged.NoChanges || unchanged.ProjectOutputGuidance != guidance {
		t.Fatalf("unchanged-revision delta must retain guidance: %+v", unchanged)
	}

	moved := project
	moved.CanonicalPath = filepath.Join(t.TempDir(), "moved-project")
	movedPack, err := ctxengine.BuildContextPack(cfg, store, db, moved, model.DetailMinimal, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if movedPack.Revision == pack.Revision || !strings.Contains(movedPack.ProjectOutputGuidance, moved.CanonicalPath) {
		t.Fatalf("project-root change must update revision and guidance: old=%s new=%s guidance=%s", pack.Revision, movedPack.Revision, movedPack.ProjectOutputGuidance)
	}
}

func TestContextRevisionDeltaAndBudget(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "revision-test", Name: "revision", CanonicalPath: t.TempDir()})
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
	base, err := ctxengine.BuildContextPackSince(cfg, store, db, project, model.DetailStandard, false, false, 0, "")
	if err != nil || base.Revision == "" {
		t.Fatalf("create baseline revision: revision=%q err=%v", base.Revision, err)
	}
	unchanged, err := ctxengine.BuildContextPackSince(cfg, store, db, project, model.DetailStandard, false, false, 0, base.Revision)
	if err != nil || !unchanged.NoChanges {
		t.Fatalf("expected no-change response: %+v err=%v", unchanged, err)
	}
	if _, err := store.UpsertTask(project.ID, model.TaskItem{ID: "t-new", Title: "Keep task active across harnesses", Status: "open"}); err != nil {
		t.Fatal(err)
	}
	delta, err := ctxengine.BuildContextPackSince(cfg, store, db, project, model.DetailStandard, false, false, 120, base.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if delta.NoChanges || len(delta.Changes) == 0 || len(delta.OpenTasks) != 1 {
		t.Fatalf("expected task-only delta, got %+v", delta)
	}
	md := ctxengine.FormatMarkdown(delta)
	if !strings.Contains(md, "Keep task active") || !strings.Contains(md, "shortened") {
		t.Fatalf("expected task content and visible truncation marker:\n%s", md)
	}
}

func TestRecoveryUsesImportedRequirementWithoutHandoff(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "recovery-test", Name: "recovery", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	unique := "Preserve the signed webhook nonce across the retry boundary"
	fixture, err := os.ReadFile(filepath.Join("..", "adapters", "testdata", "opencode-v1-export.json"))
	if err != nil {
		t.Fatal(err)
	}
	workspace := project.CanonicalPath
	fixture = []byte(strings.ReplaceAll(string(fixture), "/workspace/demo", workspace))
	fixture = []byte(strings.ReplaceAll(string(fixture), "Continue the shared task", unique))
	fixturePath := filepath.Join(home, "opencode-export.json")
	if err := os.WriteFile(fixturePath, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	commandPath := filepath.Join(home, "opencode")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 1.18.18; exit 0; fi\nif [ \"$1\" = \"export\" ]; then cat '" + fixturePath + "'; exit 0; fi\nexit 2\n"
	if err := os.WriteFile(commandPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	adapter := &adapters.OpenCodeAdapter{Command: commandPath}
	imported, err := adapter.ImportIncremental(adapters.DiscoveredSession{ID: "ses_fixture_01", Agent: model.ProviderOpenCode, Workspace: workspace, SourceFile: "opencode:ses_fixture_01", UpdatedAt: time.UnixMilli(1795798100000).UTC()}, index.Watermark{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.AppendEvents(project.ID, imported.Events)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC().Add(time.Second)
	_, err = store.AppendEvents(project.ID, []model.Event{{ID: "codex-context-wrapper", SessionID: "wrapper-session", Agent: model.ProviderCodex,
		Type: model.EventUserMessage, Content: `<codex_internal_context source="goal"> Continue working toward the active thread goal.`, Timestamp: stamp,
		Provenance: model.Provenance{Source: "codex:wrapper-session", Agent: model.ProviderCodex, Timestamp: stamp, Confidence: model.ConfidenceObserved}}})
	if err != nil {
		t.Fatal(err)
	}
	envStamp := stamp.Add(time.Second)
	_, err = store.AppendEvents(project.ID, []model.Event{{ID: "codex-environment-wrapper", SessionID: "wrapper-session", Agent: model.ProviderCodex,
		Type: model.EventUserMessage, Content: `<environment_context><current_date>2026-11-29</current_date></environment_context>`, Timestamp: envStamp,
		Provenance: model.Provenance{Source: "codex:wrapper-session", Agent: model.ProviderCodex, Timestamp: envStamp, Confidence: model.ConfidenceObserved}}})
	if err != nil {
		t.Fatal(err)
	}
	// Keep this event older than the fixed OpenCode fixture timestamp so the
	// test remains stable regardless of when it runs.
	staleStamp := time.UnixMilli(1795798000000).UTC().Add(-time.Hour)
	_, err = store.AppendEvents(project.ID, []model.Event{{ID: "late-imported-old-request", SessionID: "old-session", Agent: model.ProviderClaude,
		Type: model.EventUserMessage, Content: "Old request discovered by a later sync", Timestamp: staleStamp,
		Provenance: model.Provenance{Source: "claude:old-session", Agent: model.ProviderClaude, Timestamp: staleStamp, Confidence: model.ConfidenceObserved}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	pack, err := ctxengine.BuildContextPack(cfg, store, nil, project, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if pack.LatestUserRequest != unique {
		t.Fatalf("expected request recovered from imported session history, got %q", pack.LatestUserRequest)
	}
	if !strings.Contains(strings.Join(pack.Contradictions, " "), "No manual HANDOFF.md") {
		t.Fatalf("expected explicit no-handoff recovery notice, got %v", pack.Contradictions)
	}
}

func TestContextPackFlagsStaleGitState(t *testing.T) {
	repo := t.TempDir()
	gitTestCommand(t, repo, "init", "-b", "main")
	gitTestCommand(t, repo, "config", "user.name", "AgentBridge Test")
	gitTestCommand(t, repo, "config", "user.email", "agentbridge-test@example.invalid")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("test repo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTestCommand(t, repo, "add", "README.md")
	gitTestCommand(t, repo, "commit", "-m", "initial")
	if err := os.WriteFile(filepath.Join(repo, "new-file.txt"), []byte("uncommitted\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := storage.NewStore(t.TempDir(), true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "stale-git-state", Name: "stale", CanonicalPath: repo})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteProjectFile(project.ID, "STATE.md", "# State\n\n- Git Branch: `previous` (`deadbee`)\n- Dirty Files: 0\n"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	pack, err := ctxengine.BuildContextPack(cfg, store, nil, project, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(pack.Contradictions, " ")
	if !strings.Contains(joined, "STATE.md records Git branch `previous` at `deadbee`") || !strings.Contains(joined, "live Git is `main` at") {
		t.Fatalf("expected stale branch/revision warning, got %v", pack.Contradictions)
	}
	if !strings.Contains(joined, "STATE.md records 0 dirty paths, but live Git reports 1") {
		t.Fatalf("expected stale dirty-count warning, got %v", pack.Contradictions)
	}
}

func gitTestCommand(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, output)
	}
}

func TestLatestUserRequestTruncationKeepsUnicodeValid(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "unicode-request", Name: "unicode", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC()
	_, err = store.AppendEvents(project.ID, []model.Event{{ID: "long-user-request", SessionID: "s", Agent: model.ProviderCodex, Type: model.EventUserMessage, Content: strings.Repeat("Я", 600), Timestamp: stamp,
		Provenance: model.Provenance{Source: "codex:s", Agent: model.ProviderCodex, Timestamp: stamp, Confidence: model.ConfidenceObserved}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	pack, err := ctxengine.BuildContextPack(cfg, store, nil, project, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(pack.LatestUserRequest) || utf8.RuneCountInString(pack.LatestUserRequest) > 503 {
		t.Fatalf("latest request truncation damaged UTF-8 or exceeded rune limit: %q", pack.LatestUserRequest)
	}
}

func TestContinuationNudgeKeepsLatestSubstantiveRequest(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "continue-request", Name: "continue", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC()
	_, err = store.AppendEvents(project.ID, []model.Event{
		{ID: "task-request", SessionID: "from-codex", Agent: model.ProviderCodex, Type: model.EventUserMessage, Content: "Подготовь черновые экспертные выводы для заполненных сочетаний подразделение × способность", Timestamp: stamp,
			Provenance: model.Provenance{Source: "codex:task", Agent: model.ProviderCodex, Timestamp: stamp, Confidence: model.ConfidenceObserved}},
		{ID: "continue-prompt", SessionID: "from-antigravity", Agent: model.ProviderAntigravity, Type: model.EventUserMessage, Content: "Продолжай, там была другая задачка", Timestamp: stamp.Add(time.Second),
			Provenance: model.Provenance{Source: "antigravity:continue", Agent: model.ProviderAntigravity, Timestamp: stamp.Add(time.Second), Confidence: model.ConfidenceObserved}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	pack, err := ctxengine.BuildContextPack(cfg, store, nil, project, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "Подготовь черновые экспертные выводы для заполненных сочетаний подразделение × способность"
	if pack.LatestUserRequest != want {
		t.Fatalf("continuation nudge replaced the active request: got %q, want %q", pack.LatestUserRequest, want)
	}
	if !strings.Contains(pack.NextStep, want) {
		t.Fatalf("fallback next step did not preserve the active request: %q", pack.NextStep)
	}
}

func TestMarkdownByteBudgetTruncationKeepsUTF8Valid(t *testing.T) {
	pack := model.ContextPack{ProjectID: "p", ProjectName: "truncate", DetailLevel: model.DetailStandard, LatestUserRequest: "X"}
	baseline := ctxengine.FormatMarkdownWithBudget(pack, 10_000)
	contentOffset := strings.Index(baseline, "X")
	if contentOffset < 0 || contentOffset >= 7_999 {
		t.Fatalf("unexpected context layout; marker offset=%d", contentOffset)
	}
	// Place the first byte of a two-byte Russian rune at the final byte of the
	// standard level's 8,000-byte cap, where slicing by bytes used to split it.
	pack.LatestUserRequest = strings.Repeat("a", 7_999-contentOffset) + "Я" + strings.Repeat("z", 100)
	formatted := ctxengine.FormatMarkdownWithBudget(pack, 10_000)
	if utf8.ValidString(formatted) {
		return
	}
	t.Fatal("Markdown byte-budget truncation split a UTF-8 rune")
}

func TestJSONContextBudgetKeepsOpenTaskAndMarksTruncation(t *testing.T) {
	pack := model.ContextPack{ProjectID: "p", ProjectName: "budget", DetailLevel: model.DetailStandard, Goal: strings.Repeat("goal ", 1800), ActualState: strings.Repeat("state ", 1200), OpenTasks: []string{"- [t-current] Continue the active task"}, RecentActions: []string{strings.Repeat("action ", 500)}}
	bounded := ctxengine.BoundContextPackJSON(pack, 400)
	if !bounded.BudgetTruncated || bounded.EstimatedTokens > 400 {
		t.Fatalf("pack not bounded or marked: %+v", bounded)
	}
	data, err := json.Marshal(bounded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Continue the active task") {
		t.Fatalf("active task was discarded by JSON budget: %s", data)
	}
}
