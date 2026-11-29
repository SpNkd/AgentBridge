package storage

import (
	"testing"

	"github.com/sergpolozov/agentbridge/internal/model"
)

func TestRolesAndTaskRoleTags(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, true)
	proj, err := st.EnsureProjectLayout(model.Project{
		ID:            "proj-roles-1",
		Name:          "roles-demo",
		CanonicalPath: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.UpsertRole(proj.ID, "Сол", "Проектируй архитектуру для более слабой модели."); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertRole(proj.ID, "Луна", "Реализуй задачи по плану."); err != nil {
		t.Fatal(err)
	}

	roles, err := st.ReadRoles(proj.ID)
	if err != nil || len(roles) != 2 {
		t.Fatalf("expected 2 roles, got %+v (err=%v)", roles, err)
	}
	sol, ok, err := st.FindRole(proj.ID, "сол")
	if err != nil || !ok || sol.Name != "Сол" {
		t.Fatalf("expected case-insensitive role lookup for Сол, got %+v ok=%v err=%v", sol, ok, err)
	}

	if _, err := st.UpsertTask(proj.ID, model.TaskItem{ID: "t-luna", Title: "Implement parser", Status: "open", Role: "Луна"}); err != nil {
		t.Fatal(err)
	}
	tasks, err := st.ListTasks(proj.ID)
	if err != nil || len(tasks) != 1 || tasks[0].Role != "Луна" {
		t.Fatalf("expected task with role Луна, got %+v (err=%v)", tasks, err)
	}
}
