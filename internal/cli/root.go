package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/sergpolozov/agentbridge/internal/config"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/resolver"
	"github.com/sergpolozov/agentbridge/internal/storage"
	"github.com/sergpolozov/agentbridge/internal/syncer"
	"github.com/sergpolozov/agentbridge/internal/tui"
	"github.com/spf13/cobra"
)

type appEnv struct {
	cfg     config.Config
	store   *storage.Store
	db      *index.DB
	res     *resolver.Resolver
	project string
	asJSON  bool
}

// NewRootCmd constructs the AgentBridge Cobra CLI.
func NewRootCmd() *cobra.Command {
	env := &appEnv{}

	root := &cobra.Command{
		Use:     "agentbridge",
		Version: "0.2.0-dev",
		Short:   "Shared project memory and continuity for interchangeable AI harnesses",
		Long:    "AgentBridge lets any connected harness or session resume the same project from current shared memory, imported history, and live repository state.",
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			home, err := config.AgentBridgeHome()
			if err != nil {
				return err
			}
			cfg, err := config.Load(home)
			if err != nil {
				return err
			}
			env.cfg = cfg
			env.store = storage.NewStore(home, cfg.Security.RedactSecrets)
			if err := env.store.EnsureBaseDirs(); err != nil {
				return err
			}
			env.res = resolver.New(env.store)

			// Open/rebuild SQLite FTS5 index if needed.
			db, _, err := syncer.EnsureIndex(env.store, "")
			if err != nil {
				return err
			}
			env.db = db
			return nil
		},
		PersistentPostRun: func(_ *cobra.Command, _ []string) {
			if env.db != nil {
				_ = env.db.Close()
			}
		},
		RunE: func(_ *cobra.Command, _ []string) error {
			proj, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			return tui.Run(env.cfg, env.store, env.db, proj)
		},
	}

	root.PersistentFlags().StringVarP(&env.project, "project", "p", "", "Project path or ID (defaults to current working directory)")
	root.PersistentFlags().BoolVar(&env.asJSON, "json", false, "Output machine-readable JSON")

	root.AddCommand(
		newInitCmd(env),
		newDoctorCmd(env),
		newProjectsCmd(env),
		newSyncCmd(env),
		newWatchCmd(env),
		newStatusCmd(env),
		newSessionsCmd(env),
		newContextCmd(env),
		newRolesCmd(env),
		newStatsCmd(env),
		newMemoryCmd(env),
		newSearchCmd(env),
		newTimelineCmd(env),
		newHandoffCmd(env),
		newCheckpointCmd(env),
		newFinishCmd(env),
		newReindexCmd(env),
		newMCPCmd(env),
		newIntegrationsCmd(env),
		newTUICmd(env),
	)
	return root
}

func (e *appEnv) targetCWD() (string, error) {
	if e.project != "" {
		return e.project, nil
	}
	return os.Getwd()
}

func (e *appEnv) resolveProject(autoInit bool) (model.Project, bool, error) {
	if e.project != "" {
		if p, err := e.store.LoadProject(e.project); err == nil {
			return p, false, nil
		}
	}
	cwd, err := e.targetCWD()
	if err != nil {
		return model.Project{}, false, err
	}
	if autoInit {
		return e.res.ResolveOrInit(cwd)
	}
	p, ok, err := e.res.ResolveExisting(cwd)
	if err != nil {
		return model.Project{}, false, err
	}
	if !ok {
		return model.Project{}, false, fmt.Errorf("no AgentBridge project found for %q (run `agentbridge init`)", cwd)
	}
	return p, false, nil
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
