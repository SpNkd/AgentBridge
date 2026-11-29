package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/sergpolozov/agentbridge/internal/adapters"
	mcpserver "github.com/sergpolozov/agentbridge/internal/mcp"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/syncer"
	"github.com/sergpolozov/agentbridge/internal/tui"
	"github.com/spf13/cobra"
)

func newWatchCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "watch",
		Short: "Watch agent session directories and auto-sync incremental changes",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			watcher, err := fsnotify.NewWatcher()
			if err != nil {
				return err
			}
			defer func() { _ = watcher.Close() }()

			for _, ad := range adapters.Registry(env.cfg) {
				for _, t := range ad.ScanTargets() {
					if t.Exists {
						_ = watcher.Add(t.Path)
					}
				}
			}
			_ = watcher.Add(proj.CanonicalPath)

			fmt.Printf("Watching project %s (%s). Press Ctrl+C to stop.\n", proj.Name, proj.ID)
			sigCh := make(chan os.Signal, 1)
			signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

			debounce := time.Duration(env.cfg.Sync.WatchDebounceMs) * time.Millisecond
			timer := time.NewTimer(100 * time.Millisecond)
			for {
				select {
				case <-sigCh:
					fmt.Println("\nStopping watch.")
					return nil
				case _, ok := <-watcher.Events:
					if !ok {
						return nil
					}
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(debounce)
				case <-timer.C:
					stats, err := syncer.SyncProject(env.cfg, env.store, env.db, proj)
					if err == nil && stats.EventsImported > 0 {
						_ = syncer.UpdateStateSummary(env.store, proj, stats)
						fmt.Printf("[%s] Synced %d new events\n", time.Now().Format("15:04:05"), stats.EventsImported)
					}
				}
			}
		},
	}
}

func newMemoryCmd(env *appEnv) *cobra.Command {
	memCmd := &cobra.Command{
		Use:   "memory",
		Short: "List or add durable project memory entries",
	}
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List stored memory entries",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(false)
			if err != nil {
				return err
			}
			mems, err := env.store.ListMemories(proj.ID)
			if err != nil {
				return err
			}
			if env.asJSON {
				return printJSON(mems)
			}
			for _, m := range mems {
				fmt.Printf("- [%s] %s (%s, %s)\n  %s\n", m.Category, m.Title, m.Provenance.Agent, m.Provenance.Confidence, m.Content)
			}
			return nil
		},
	}
	var title, content, category string
	addCmd := &cobra.Command{
		Use:   "add",
		Short: "Add a memory entry with provenance",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			if title == "" || content == "" {
				return fmt.Errorf("--title and --content are required")
			}
			m, err := env.store.SaveMemory(proj.ID, model.MemoryEntry{
				Title:    title,
				Category: category,
				Content:  content,
				Provenance: model.Provenance{
					Source:     "cli:memory_add",
					Agent:      model.ProviderManual,
					Timestamp:  time.Now().UTC(),
					Confidence: model.ConfidenceConfirmed,
				},
			})
			if err != nil {
				return err
			}
			_, _ = env.db.RebuildProject(env.store, proj.ID)
			if env.asJSON {
				return printJSON(m)
			}
			fmt.Printf("Saved memory %s at %s\n", m.ID, m.FilePath)
			return nil
		},
	}
	addCmd.Flags().StringVar(&title, "title", "", "Memory title")
	addCmd.Flags().StringVar(&content, "content", "", "Memory content")
	addCmd.Flags().StringVar(&category, "category", "note", "Category (architecture, convention, bugfix, note)")
	memCmd.AddCommand(listCmd, addCmd)
	return memCmd
}

func newSearchCmd(env *appEnv) *cobra.Command {
	var limit int
	var kind string
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Full-text search across project events, memory, and decisions (SQLite FTS5)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			proj, _, err := env.resolveProject(false)
			if err != nil {
				return err
			}
			q := strings.Join(args, " ")
			hits, err := env.db.Search(proj.ID, q, kind, limit)
			if err != nil {
				return err
			}
			if env.asJSON {
				return printJSON(hits)
			}
			if len(hits) == 0 {
				fmt.Println("No matches found.")
				return nil
			}
			for _, h := range hits {
				fmt.Printf("[%s | %s] %s\n  %s\n  Source: %s\n\n", h.Kind, h.Agent, h.Title, h.Snippet, h.SourcePath)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum results")
	cmd.Flags().StringVar(&kind, "kind", "", "Filter by kind (memory, decision, user_message, agent_message, etc.)")
	return cmd
}

func newTimelineCmd(env *appEnv) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "timeline",
		Short: "Show chronological timeline of normalized project events",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(false)
			if err != nil {
				return err
			}
			events, err := env.store.ReadEvents(proj.ID, limit)
			if err != nil {
				return err
			}
			if env.asJSON {
				return printJSON(events)
			}
			for _, ev := range events {
				fmt.Printf("%s [%-11s | %-14s] %s: %s\n",
					ev.Timestamp.Format("2006-01-02 15:04:05"), ev.Agent, ev.Type, ev.Title, strings.ReplaceAll(ev.Content, "\n", " "))
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 30, "Number of recent events")
	return cmd
}

func newHandoffCmd(env *appEnv) *cobra.Command {
	var summary, nextStep string
	cmd := &cobra.Command{
		Use:   "handoff",
		Short: "Create or display HANDOFF.md for the next agent",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			if summary == "" && nextStep == "" {
				content, err := env.store.ReadProjectFile(proj.ID, "HANDOFF.md")
				if err != nil {
					return err
				}
				fmt.Print(content)
				return nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "# Handoff — %s\n\n_Created: %s_\n\n", proj.Name, time.Now().UTC().Format(time.RFC3339))
			if summary != "" {
				fmt.Fprintf(&b, "## Summary\n%s\n\n", summary)
			}
			if nextStep != "" {
				fmt.Fprintf(&b, "## Next Step\n%s\n", nextStep)
			}
			if err := env.store.WriteProjectFile(proj.ID, "HANDOFF.md", b.String()); err != nil {
				return err
			}
			_, _ = env.db.RebuildProject(env.store, proj.ID)
			fmt.Println("Updated HANDOFF.md")
			return nil
		},
	}
	cmd.Flags().StringVar(&summary, "summary", "", "Summary of work completed")
	cmd.Flags().StringVar(&nextStep, "next", "", "Next concrete step for the incoming agent")
	return cmd
}

func newCheckpointCmd(env *appEnv) *cobra.Command {
	var title, summary string
	cmd := &cobra.Command{
		Use:   "checkpoint",
		Short: "Save a point-in-time checkpoint to checkpoints/",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			if title == "" {
				title = "Manual checkpoint"
			}
			path, err := env.store.SaveCheckpoint(proj.ID, title, summary, model.Provenance{
				Source:     "cli:checkpoint",
				Agent:      model.ProviderManual,
				Timestamp:  time.Now().UTC(),
				Confidence: model.ConfidenceConfirmed,
			})
			if err != nil {
				return err
			}
			fmt.Println("Saved checkpoint:", path)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Checkpoint title")
	cmd.Flags().StringVar(&summary, "summary", "", "Checkpoint summary")
	return cmd
}

func newReindexCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "reindex",
		Short: "Rebuild the SQLite FTS5 search index from the file-first Markdown/JSONL store",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(false)
			if err != nil {
				return err
			}
			count, err := env.db.RebuildProject(env.store, proj.ID)
			if err != nil {
				return err
			}
			if env.asJSON {
				return printJSON(map[string]any{"project_id": proj.ID, "indexed_items": count})
			}
			fmt.Printf("Rebuilt FTS5 index for %s: %d items indexed.\n", proj.ID, count)
			return nil
		},
	}
}

func newMCPCmd(env *appEnv) *cobra.Command {
	var readOnly bool
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Start the project-bound MCP stdio server",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			srv := &mcpserver.Server{
				Cfg:      env.cfg,
				Store:    env.store,
				DB:       env.db,
				Project:  proj,
				ReadOnly: readOnly,
			}
			return srv.Run(ctx)
		},
	}
	cmd.Flags().BoolVar(&readOnly, "read-only", false, "Expose only read-only MCP tools")
	return cmd
}

func newIntegrationsCmd(env *appEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "integrations",
		Short: "List or manage integrations for interchangeable agent harnesses",
		RunE: func(_ *cobra.Command, _ []string) error {
			cwd, _ := env.targetCWD()
			fmt.Printf("# AgentBridge Integration Instructions (Project: %s)\n\n", cwd)
			fmt.Println("Supported harnesses are peers: Claude Code, Codex, Gemini CLI, Antigravity, and OpenCode.")
			fmt.Println("Before continuing: agentbridge context --level standard (or use MCP get_project_context).")
			fmt.Println("CLI fallback: agentbridge context --since <revision>; agentbridge finish --completed <short delta>.")
			return nil
		},
	}
	list := &cobra.Command{Use: "list", Short: "List supported peer harnesses", Run: func(cmd *cobra.Command, _ []string) {
		fmt.Fprintln(cmd.OutOrStdout(), "claude-code\ncodex\ngemini\nantigravity\nopencode")
	}}
	setup := &cobra.Command{Use: "setup", Short: "Prepare a harness integration", Args: cobra.NoArgs}
	setup.AddCommand(newOpenCodeSetupCmd(env))
	verify := &cobra.Command{Use: "verify", Short: "Verify a harness integration", Args: cobra.NoArgs}
	verify.AddCommand(newOpenCodeVerifyCmd(env))
	remove := &cobra.Command{Use: "remove", Short: "Remove a harness integration", Args: cobra.NoArgs}
	remove.AddCommand(newOpenCodeRemoveCmd(env))
	cmd.AddCommand(list, setup, verify, remove)
	return cmd
}

func newTUICmd(env *appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Launch the interactive Bubble Tea terminal UI",
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			return tui.Run(env.cfg, env.store, env.db, proj)
		},
	}
}
