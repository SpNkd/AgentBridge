package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sergpolozov/agentbridge/internal/model"
)

func TestConcurrentAppendAndVersionConflict(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, true)
	proj, err := st.EnsureProjectLayout(model.Project{
		ID:            "proj-test-1",
		Name:          "test",
		CanonicalPath: "/tmp/test-proj",
	})
	if err != nil {
		t.Fatalf("EnsureProjectLayout: %v", err)
	}

	// Concurrent event appends should not corrupt JSONL or lose events.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			var evs []model.Event
			for i := 0; i < 10; i++ {
				evs = append(evs, model.Event{
					ID:        fmt.Sprintf("ev-%d-%d", gid, i),
					SessionID: "sess-1",
					Agent:     model.ProviderClaude,
					Type:      model.EventAgentMessage,
					Title:     "msg",
					Content:   fmt.Sprintf("goroutine %d item %d", gid, i),
					Timestamp: time.Now().UTC(),
				})
			}
			if _, err := st.AppendEvents(proj.ID, evs); err != nil {
				t.Errorf("AppendEvents: %v", err)
			}
		}(g)
	}
	wg.Wait()

	all, err := st.ReadEvents(proj.ID, 0)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	if len(all) != 80 {
		t.Fatalf("expected 80 deduplicated events, got %d", len(all))
	}

	// Optimistic version conflict test.
	updated, err := st.UpdateProject(proj, proj.Version)
	if err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if updated.Version != proj.Version+1 {
		t.Fatalf("expected version %d, got %d", proj.Version+1, updated.Version)
	}
	if _, err := st.UpdateProject(proj, proj.Version); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
}

func TestAppendEventsKeepsLongContentUpdatesWithCollidingLegacyID(t *testing.T) {
	store := NewStore(t.TempDir(), true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "event-collision", Name: "collision", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.Repeat("x", 128)
	base := model.Event{ID: "legacy-prefix-id", SessionID: "session", Agent: model.ProviderOpenCode, Type: model.EventAgentMessage, Title: "response", Timestamp: time.Now().UTC()}
	first := base
	first.Content = prefix + "old suffix"
	if added, err := store.AppendEvents(project.ID, []model.Event{first}); err != nil || added != 1 {
		t.Fatalf("append initial event: added=%d err=%v", added, err)
	}
	updated := base
	updated.Content = prefix + "new suffix"
	if added, err := store.AppendEvents(project.ID, []model.Event{updated}); err != nil || added != 1 {
		t.Fatalf("append changed event with same legacy ID: added=%d err=%v", added, err)
	}
	all, err := store.ReadEvents(project.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[1].Content != updated.Content || all[0].ID == all[1].ID {
		t.Fatalf("changed event was lost or not versioned: %+v", all)
	}
	if added, err := store.AppendEvents(project.ID, []model.Event{updated}); err != nil || added != 0 {
		t.Fatalf("replaying changed event should deduplicate: added=%d err=%v", added, err)
	}
}

func TestProjectTransactionRecoversAndIsIdempotent(t *testing.T) {
	store := NewStore(t.TempDir(), true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "tx-project", Name: "tx", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"TASKS.md": []byte("# Tasks\n\n- [ ] [t-1] Continue same task\n"), "STATE.md": []byte("# State\n\nrevision: r1\n")}
	if err := store.ApplyProjectTransaction(project.ID, files); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyProjectTransaction(project.ID, files); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(store.ProjectDir(project.ID), name))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Fatalf("%s changed across idempotent replay", name)
		}
	}

	tx := projectTransaction{ID: "interrupted", Files: []transactionFile{{Path: "TASKS.md", Data: []byte("recovered task state\n")}, {Path: "HANDOFF.md", Data: []byte("recovered context\n")}}}
	journal, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(store.ProjectDir(project.ID), ".transactions", "interrupted.json")
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath, journal, 0o600); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.RecoverProjectTransactions(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("expected 1 recovered transaction, got %d", recovered)
	}
	for name, want := range map[string]string{"TASKS.md": "recovered task state\n", "HANDOFF.md": "recovered context\n"} {
		got, err := os.ReadFile(filepath.Join(store.ProjectDir(project.ID), name))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("recovery failed for %s: %q", name, got)
		}
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("expected recovered journal removal, got %v", err)
	}
	again, err := store.RecoverProjectTransactions(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again != 0 {
		t.Fatalf("repeated recovery should be a no-op, got %d", again)
	}
}
