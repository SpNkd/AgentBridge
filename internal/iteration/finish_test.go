package iteration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sergpolozov/agentbridge/internal/config"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

func TestFinishAtomicallyPersistsIterationAndIsIdempotent(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "finish-project", Name: "finish", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteProjectFile(project.ID, "GOAL.md", "# Goal\nKeep the same task across harnesses.\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertTask(project.ID, model.TaskItem{ID: "t-current", Title: "Implement current protocol", Status: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveDecision(project.ID, model.Decision{ID: "d-prior", Title: "Harnesses are peers", Status: "accepted", Decision: "Any harness can resume the task."}); err != nil {
		t.Fatal(err)
	}
	db, err := index.Open(filepath.Join(home, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	cfg.Providers.ClaudeHome = filepath.Join(home, "none-claude")
	cfg.Providers.CodexHome = filepath.Join(home, "none-codex")
	cfg.Providers.GeminiHome = filepath.Join(home, "none-gemini")
	cfg.Providers.AntigravityHome = filepath.Join(home, "none-antigravity")
	cfg.Providers.OpenCodeHome = filepath.Join(home, "none-opencode")
	delta := Delta{Completed: []string{"Added project-scoped OpenCode import."}, Decisions: []string{"All harnesses remain interchangeable."}, Remaining: []string{"Finish OpenCode integration setup."}, Blockers: []string{"Live OpenCode transition requires user action."}, TaskID: "t-current", TaskStatus: "done"}
	first, err := Finish(cfg, store, db, project, delta)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision == "" || first.SemanticDeltaBytes == 0 || first.SemanticDeltaEstimatedTokens == 0 {
		t.Fatalf("missing revision/delta metrics: %+v", first)
	}
	if len(first.PreviousTasks) != 1 || !strings.Contains(first.PreviousTasks[0], "t-current") || len(first.PreviousDecisions) != 1 || !strings.Contains(first.PreviousDecisions[0], "d-prior") {
		t.Fatalf("prior task/decision facts were not automatically collected: %+v", first)
	}
	for _, path := range []string{"TASKS.md", "STATE.md", "HANDOFF.md", filepath.Join("checkpoints", filepath.Base(first.Checkpoint))} {
		if _, err := os.Stat(filepath.Join(store.ProjectDir(project.ID), path)); err != nil {
			t.Fatalf("expected transaction output %s: %v", path, err)
		}
	}
	tasks, err := store.ReadProjectFile(project.ID, "TASKS.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tasks, "[x] [t-current] Implement current protocol") || !strings.Contains(tasks, "Finish OpenCode integration setup") || !strings.Contains(tasks, "Resolve blocker:") {
		t.Fatalf("task file did not reflect iteration delta:\n%s", tasks)
	}
	if len(first.ObservedTests) != 0 {
		t.Fatalf("unexpected synthetic verification evidence: %+v", first.ObservedTests)
	}
	checkpoint, err := os.ReadFile(first.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(checkpoint), "Previous tasks") || !strings.Contains(string(checkpoint), "Previous decisions") {
		t.Fatalf("checkpoint omitted automatically collected prior state:\n%s", checkpoint)
	}
	second, err := Finish(cfg, store, db, project, delta)
	if err != nil {
		t.Fatal(err)
	}
	if first.Checkpoint != second.Checkpoint {
		t.Fatalf("replayed delta created duplicate checkpoint: %s != %s", first.Checkpoint, second.Checkpoint)
	}
	entries, err := os.ReadDir(filepath.Join(store.ProjectDir(project.ID), "checkpoints"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected one idempotent checkpoint, got %d", len(entries))
	}
}
