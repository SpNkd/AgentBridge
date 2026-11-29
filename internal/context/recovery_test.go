package ctxengine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sergpolozov/agentbridge/internal/config"
	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

// A crash in the middle of an iteration update leaves a replayable journal.
// Building a ContextPack must self-heal the project files from that journal and
// tell the next harness that interrupted updates were recovered.
func TestBuildContextPackRecoversInterruptedStateTransaction(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "crash-recovery", Name: "crash", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteProjectFile(project.ID, "STATE.md", "# State\n\n- Stale pre-crash state.\n"); err != nil {
		t.Fatal(err)
	}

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
		{Path: "TASKS.md", Data: []byte("# Tasks\n\n- [~] [t-crash] Continue the interrupted task\n")},
	}}
	data, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(store.ProjectDir(project.ID), ".transactions", "crash-iteration.json")
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	pack, err := ctxengine.BuildContextPack(cfg, store, nil, project, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(pack.Contradictions, " "); !strings.Contains(joined, "Recovered 1 interrupted state update") {
		t.Fatalf("expected explicit crash-recovery notice, got %v", pack.Contradictions)
	}
	if !strings.Contains(pack.ActualState, "Interrupted update recovered") {
		t.Fatalf("expected recovered state content, got %q", pack.ActualState)
	}
	if !strings.Contains(strings.Join(pack.OpenTasks, " "), "t-crash") {
		t.Fatalf("expected recovered task list, got %v", pack.OpenTasks)
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("expected journal removal after replay, got %v", err)
	}
	if n, err := store.RecoverProjectTransactions(project.ID); err != nil || n != 0 {
		t.Fatalf("repeated recovery must be a no-op: n=%d err=%v", n, err)
	}

	pack2, err := ctxengine.BuildContextPack(cfg, store, nil, project, model.DetailStandard, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(pack2.Contradictions, " "); strings.Contains(joined, "interrupted state update") {
		t.Fatalf("recovery notice must appear only once, got %v", pack2.Contradictions)
	}
}
