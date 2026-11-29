package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/sergpolozov/agentbridge/internal/adapters"
	"github.com/sergpolozov/agentbridge/internal/config"
	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/resolver"
	"github.com/sergpolozov/agentbridge/internal/syncer"
	"github.com/spf13/cobra"
)

func newInitCmd(env *appEnv) *cobra.Command {
	var goal string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize AgentBridge storage for the current project",
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := config.Save(env.store.Home, env.cfg); err != nil {
				return err
			}
			proj, created, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			if goal != "" {
				content := fmt.Sprintf("# Goal — %s\n\n_Updated: %s_\n\n%s\n", proj.Name, time.Now().UTC().Format(time.RFC3339), goal)
				if err := env.store.WriteProjectFile(proj.ID, "GOAL.md", content); err != nil {
					return err
				}
			}
			stats, _ := syncer.SyncProject(env.cfg, env.store, env.db, proj)
			_ = syncer.UpdateStateSummary(env.store, proj, stats)
			if env.asJSON {
				return printJSON(map[string]any{"project": proj, "created": created, "sync": stats})
			}
			fmt.Printf("Initialized project %s (%s) at %s\n", proj.Name, proj.ID, env.store.ProjectDir(proj.ID))
			fmt.Printf("Synced %d sessions (%d events imported).\n", stats.SessionsMatched, stats.EventsImported)
			return nil
		},
	}
	cmd.Flags().StringVar(&goal, "goal", "", "Initial project goal to write to GOAL.md")
	return cmd
}

func newDoctorCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check local environment, agent stores, permissions, and index health",
		RunE: func(_ *cobra.Command, _ []string) error {
			type check struct {
				Name   string `json:"name"`
				Status string `json:"status"`
				Detail string `json:"detail"`
			}
			var checks []check

			checks = append(checks, check{
				Name:   "storage_home",
				Status: "PASS",
				Detail: env.store.Home,
			})
			idxPath := filepath.Join(env.store.Home, "index.db")
			if _, err := os.Stat(idxPath); err == nil {
				checks = append(checks, check{Name: "sqlite_fts5_index", Status: "PASS", Detail: idxPath})
			} else {
				checks = append(checks, check{Name: "sqlite_fts5_index", Status: "WARN", Detail: "not created yet"})
			}
			for _, bin := range []string{"git", "claude", "codex", "gemini", "agy", "opencode"} {
				if p, err := exec.LookPath(bin); err == nil {
					checks = append(checks, check{Name: "cli:" + bin, Status: "PASS", Detail: p})
				} else {
					checks = append(checks, check{Name: "cli:" + bin, Status: "MISSING", Detail: "not on PATH"})
				}
			}
			if bridgePath, err := exec.LookPath("agentbridge"); err != nil {
				checks = append(checks, check{Name: "agentbridge_cli_protocol", Status: "MISSING", Detail: "agentbridge is not on PATH"})
			} else if err := verifyAgentBridgeCLI(bridgePath); err != nil {
				checks = append(checks, check{Name: "agentbridge_cli_protocol", Status: "WARN", Detail: err.Error()})
			} else {
				checks = append(checks, check{Name: "agentbridge_cli_protocol", Status: "PASS", Detail: bridgePath + " supports context revisions and finish"})
			}
			for _, ad := range adapters.Registry(env.cfg) {
				for _, t := range ad.ScanTargets() {
					st := "MISSING"
					if t.Exists {
						st = "PASS"
					}
					checks = append(checks, check{
						Name:   fmt.Sprintf("store:%s", t.Provider),
						Status: st,
						Detail: t.Path,
					})
				}
			}

			if env.asJSON {
				return printJSON(checks)
			}
			for _, c := range checks {
				fmt.Printf("[%-7s] %-22s %s\n", c.Status, c.Name, c.Detail)
			}
			return nil
		},
	}
}

func newProjectsCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "projects",
		Short: "List all registered AgentBridge projects",
		RunE: func(_ *cobra.Command, _ []string) error {
			projects, err := env.store.ListProjects()
			if err != nil {
				return err
			}
			if env.asJSON {
				return printJSON(projects)
			}
			if len(projects) == 0 {
				fmt.Println("No projects registered yet. Run `agentbridge init` inside a project.")
				return nil
			}
			for _, p := range projects {
				fmt.Printf("%-28s  %s  (updated %s)\n", p.ID, p.CanonicalPath, p.UpdatedAt.Format(time.RFC3339))
			}
			return nil
		},
	}
}

func newSyncCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "sync",
		Short: "Incrementally import sessions and memory for the current project",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			stats, err := syncer.SyncProject(env.cfg, env.store, env.db, proj)
			if err != nil {
				return err
			}
			_ = syncer.UpdateStateSummary(env.store, proj, stats)
			if env.asJSON {
				return printJSON(stats)
			}
			fmt.Printf("Project: %s (%s)\n", proj.Name, proj.ID)
			fmt.Printf("Scanned: %d sessions | Matched: %d | Imported events: %d | Memories: %d\n",
				stats.SessionsScanned, stats.SessionsMatched, stats.EventsImported, stats.MemoriesUpdated)
			for _, w := range stats.Warnings {
				fmt.Printf("Warning: %s\n", w)
			}
			return nil
		},
	}
}

func newStatusCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show current project status, git state, tasks, and recent sessions",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(false)
			if err != nil {
				return err
			}
			sessions, _ := env.store.ListSessions(proj.ID)
			tasks, _ := env.store.ListTasks(proj.ID)
			memories, _ := env.store.ListMemories(proj.ID)
			decs, _ := env.store.ListDecisions(proj.ID)
			git := resolver.GitSnapshot(proj.CanonicalPath)

			openTasks := 0
			for _, t := range tasks {
				if t.Status != "done" {
					openTasks++
				}
			}

			summary := map[string]any{
				"project":        proj,
				"git":            git,
				"sessions_count": len(sessions),
				"open_tasks":     openTasks,
				"memories_count": len(memories),
				"decisions":      len(decs),
			}
			if env.asJSON {
				return printJSON(summary)
			}
			fmt.Printf("Project:   %s (%s)\n", proj.Name, proj.ID)
			fmt.Printf("Path:      %s\n", proj.CanonicalPath)
			if git.IsRepo {
				fmt.Printf("Git:       %s (%s), %d dirty files\n", git.Branch, git.HeadSHA, len(git.DirtyFiles))
			}
			fmt.Printf("Sessions:  %d | Open tasks: %d | Memories: %d | Decisions: %d\n",
				len(sessions), openTasks, len(memories), len(decs))
			return nil
		},
	}
}

func newSessionsCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "sessions",
		Short: "List imported sessions for the current project",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(false)
			if err != nil {
				return err
			}
			sessions, err := env.store.ListSessions(proj.ID)
			if err != nil {
				return err
			}
			if env.asJSON {
				return printJSON(sessions)
			}
			if len(sessions) == 0 {
				fmt.Println("No sessions imported yet for this project.")
				return nil
			}
			for _, s := range sessions {
				fmt.Printf("[%-11s] %-36s  %s  (%d events)  %s\n",
					s.Agent, s.ID, s.UpdatedAt.Format("2006-01-02 15:04"), s.EventCount, s.LatestPrompt)
			}
			return nil
		},
	}
}

func newContextCmd(env *appEnv) *cobra.Command {
	var levelStr string
	var includeGlobal bool
	var noSync bool
	var maxTokens int
	var since string
	var role string

	cmd := &cobra.Command{
		Use:   "context",
		Short: "Generate an up-to-date Context Pack for continuing work in any agent",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			level := ctxengine.ParseDetailLevel(levelStr)
			pack, err := ctxengine.BuildContextPackWithRole(env.cfg, env.store, env.db, proj, level, includeGlobal, !noSync, maxTokens, since, role)
			if err != nil {
				return err
			}
			if env.asJSON {
				pack = ctxengine.BoundContextPackJSON(pack, pack.MaxTokens)
				return printJSON(pack)
			}
			fmt.Print(ctxengine.FormatMarkdownWithBudget(pack, maxTokens))
			return nil
		},
	}
	cmd.Flags().StringVar(&levelStr, "level", string(model.DetailStandard), "Context detail level: minimal|standard|detailed|full")
	cmd.Flags().BoolVar(&includeGlobal, "include-global", false, "Explicitly include global user memory")
	cmd.Flags().BoolVar(&noSync, "no-sync", false, "Skip automatic incremental sync before building context")
	cmd.Flags().IntVar(&maxTokens, "max-tokens", 0, "Override the estimated token budget (0 uses the selected level default)")
	cmd.Flags().StringVar(&since, "since", "", "Return only changes after a project context revision")
	cmd.Flags().StringVar(&role, "role", "", "Tailor the Context Pack for a user-defined role in ROLES.md")
	return cmd
}

func newRolesCmd(env *appEnv) *cobra.Command {
	rolesCmd := &cobra.Command{
		Use:   "roles",
		Short: "Manage harness-agnostic user roles in ROLES.md",
		RunE: func(_ *cobra.Command, _ []string) error {
			return listRoles(env)
		},
	}
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List defined roles",
		RunE: func(_ *cobra.Command, _ []string) error {
			return listRoles(env)
		},
	}
	var name, instructions string
	setCmd := &cobra.Command{
		Use:   "set",
		Short: "Add or update a role in ROLES.md",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			if name == "" || instructions == "" {
				return fmt.Errorf("--name and --instructions are required")
			}
			entry, err := env.store.UpsertRole(proj.ID, name, instructions)
			if err != nil {
				return err
			}
			if env.asJSON {
				return printJSON(entry)
			}
			fmt.Printf("Saved role %q in ROLES.md\n", entry.Name)
			return nil
		},
	}
	setCmd.Flags().StringVar(&name, "name", "", "Role name (e.g. Сол, Луна)")
	setCmd.Flags().StringVar(&instructions, "instructions", "", "Instructions for any agent session adopting this role")
	rolesCmd.AddCommand(listCmd, setCmd)
	return rolesCmd
}

func listRoles(env *appEnv) error {
	proj, _, err := env.resolveProject(false)
	if err != nil {
		return err
	}
	roles, err := env.store.ReadRoles(proj.ID)
	if err != nil {
		return err
	}
	if env.asJSON {
		return printJSON(roles)
	}
	if len(roles) == 0 {
		fmt.Println("No roles defined yet. Use `agentbridge roles set --name ... --instructions ...`.")
		return nil
	}
	for _, r := range roles {
		fmt.Printf("## %s\n%s\n\n", r.Name, r.Instructions)
	}
	return nil
}
