package ctxengine

import (
	"strings"
	"testing"

	"github.com/sergpolozov/agentbridge/internal/config"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

func TestContextPackRoleTailoring(t *testing.T) {
	home := t.TempDir()
	cfg := config.Default()
	cfg.Sync.AutoSyncOnContext = false
	st := storage.NewStore(home, true)
	proj, err := st.EnsureProjectLayout(model.Project{
		ID:            "proj-role-ctx",
		Name:          "role-ctx",
		CanonicalPath: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.UpsertRole(proj.ID, "Сол", "Распиши архитектуру для более слабой модели."); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertRole(proj.ID, "Луна", "Выполняй открытые задачи."); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTask(proj.ID, model.TaskItem{ID: "t-1", Title: "Design schema", Status: "open", Role: "Сол"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTask(proj.ID, model.TaskItem{ID: "t-2", Title: "Write handler", Status: "open", Role: "Луна"}); err != nil {
		t.Fatal(err)
	}

	pack, err := BuildContextPackWithRole(cfg, st, nil, proj, model.DetailStandard, false, false, 0, "", "Луна")
	if err != nil {
		t.Fatal(err)
	}
	if pack.ActiveRole != "Луна" || !strings.Contains(pack.RoleInstructions, "Выполняй") {
		t.Fatalf("expected active role Луна, got %+v", pack)
	}
	if len(pack.OpenTasks) < 2 || !strings.Contains(pack.OpenTasks[0], "t-2") {
		t.Fatalf("expected Луна's task t-2 prioritized first, got %+v", pack.OpenTasks)
	}
	md := FormatMarkdown(pack)
	if !strings.Contains(md, "## Active Role: Луна") {
		t.Fatalf("expected Active Role section in markdown:\n%s", md)
	}
}
