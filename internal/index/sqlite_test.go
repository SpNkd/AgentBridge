package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

func TestFTS5SearchAndIndexRebuildRecovery(t *testing.T) {
	home := t.TempDir()
	st := storage.NewStore(home, true)
	proj, err := st.EnsureProjectLayout(model.Project{
		ID:            "proj-fts-1",
		Name:          "fts-demo",
		CanonicalPath: "/tmp/fts-demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.SaveMemory(proj.ID, model.MemoryEntry{
		Title:    "SQLite FTS5 Rule",
		Category: "architecture",
		Content:  "SQLite FTS5 is strictly a rebuildable index, never the source of truth.",
		Provenance: model.Provenance{
			Source:     "test",
			Agent:      model.ProviderManual,
			Timestamp:  time.Now().UTC(),
			Confidence: model.ConfidenceConfirmed,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	idxPath := filepath.Join(home, "index.db")
	db, err := Open(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.RebuildProject(st, proj.ID); err != nil {
		t.Fatal(err)
	}
	hits, err := db.Search(proj.ID, "rebuildable", "", 10)
	if err != nil || len(hits) == 0 {
		t.Fatalf("expected FTS5 search hit, got %d (err=%v)", len(hits), err)
	}
	_ = db.Close()

	// Simulate index deletion / corruption and verify full recovery from files.
	if err := os.Remove(idxPath); err != nil {
		t.Fatal(err)
	}
	db2, err := Open(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db2.Close() }()
	if _, err := db2.RebuildProject(st, proj.ID); err != nil {
		t.Fatal(err)
	}
	hits2, err := db2.Search(proj.ID, "rebuildable", "", 10)
	if err != nil || len(hits2) == 0 {
		t.Fatalf("expected FTS5 search hit after rebuild, got %d (err=%v)", len(hits2), err)
	}
}
