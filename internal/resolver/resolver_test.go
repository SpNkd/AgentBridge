package resolver

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/sergpolozov/agentbridge/internal/storage"
)

func TestProjectIsolationAndSymlinks(t *testing.T) {
	home := t.TempDir()
	st := storage.NewStore(home, true)
	res := New(st)

	dirA := filepath.Join(t.TempDir(), "app")
	dirB := filepath.Join(t.TempDir(), "app")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	pA, createdA, err := res.ResolveOrInit(dirA)
	if err != nil || !createdA {
		t.Fatalf("ResolveOrInit A failed: %v, created=%v", err, createdA)
	}
	pB, createdB, err := res.ResolveOrInit(dirB)
	if err != nil || !createdB {
		t.Fatalf("ResolveOrInit B failed: %v, created=%v", err, createdB)
	}
	if pA.ID == pB.ID {
		t.Fatalf("projects with same directory name 'app' must NOT share ID %q", pA.ID)
	}

	// Symlink to dirA must resolve to pA.
	linkA := filepath.Join(t.TempDir(), "app-symlink")
	if err := os.Symlink(dirA, linkA); err != nil {
		t.Skip("symlinks not supported:", err)
	}
	resolved, ok, err := res.ResolveExisting(linkA)
	if err != nil || !ok || resolved.ID != pA.ID {
		t.Fatalf("expected symlink to resolve to %s, got %s (ok=%v, err=%v)", pA.ID, resolved.ID, ok, err)
	}
}

func TestResolveGitWorktree(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "repo")
	worktree := filepath.Join(root, "repo-worktree")
	if err := os.Mkdir(main, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(main, "init", "-q")
	runGit(main, "config", "user.email", "test@example.com")
	runGit(main, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(main, "README.md"), []byte("fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(main, "add", "README.md")
	runGit(main, "commit", "-qm", "initial")
	runGit(main, "worktree", "add", "-qb", "feature", worktree)

	store := storage.NewStore(filepath.Join(root, "state"), true)
	res := New(store)
	project, created, err := res.ResolveOrInit(main)
	if err != nil || !created {
		t.Fatalf("initialize main project: created=%v err=%v", created, err)
	}
	resolved, created, err := res.ResolveOrInit(worktree)
	if err != nil {
		t.Fatal(err)
	}
	if created || resolved.ID != project.ID {
		t.Fatalf("worktree should resolve to existing project %q; got %q (created=%v)", project.ID, resolved.ID, created)
	}
}
