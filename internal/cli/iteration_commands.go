package cli

import (
	"fmt"

	"github.com/sergpolozov/agentbridge/internal/iteration"
	"github.com/spf13/cobra"
)

func newFinishCmd(env *appEnv) *cobra.Command {
	var completed, decisions, remaining, blockers []string
	var taskID, taskStatus string
	cmd := &cobra.Command{
		Use:   "finish",
		Short: "Persist a short iteration delta and automatically collect project facts",
		Long:  "Record only semantic changes. AgentBridge syncs imported sessions and collects Git, tasks, decisions, revision, and verification evidence, then atomically updates shared state. Checkpoint and handoff are conveniences; continuing work does not require them.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, _, err := env.resolveProject(true)
			if err != nil {
				return err
			}
			result, err := iteration.Finish(env.cfg, env.store, env.db, project, iteration.Delta{
				Completed: completed, Decisions: decisions, Remaining: remaining, Blockers: blockers,
				TaskID: taskID, TaskStatus: taskStatus,
			})
			if err != nil {
				return err
			}
			if env.asJSON {
				return printJSON(result)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved iteration update. Revision before update: %s\nCheckpoint: %s\nSemantic delta: %d bytes (~%d tokens, heuristic)\nImported: %d sessions, %d new events\n",
				result.Revision, result.Checkpoint, result.SemanticDeltaBytes, result.SemanticDeltaEstimatedTokens, result.SessionsMatched, result.EventsImported)
			for _, warning := range result.Warnings {
				fmt.Fprintln(cmd.ErrOrStderr(), "Warning:", warning)
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&completed, "completed", nil, "Short completed fact (repeatable)")
	cmd.Flags().StringArrayVar(&decisions, "decision", nil, "New decision, if any (repeatable)")
	cmd.Flags().StringArrayVar(&remaining, "remaining", nil, "Remaining task (repeatable)")
	cmd.Flags().StringArrayVar(&blockers, "blocker", nil, "Current blocker (repeatable)")
	cmd.Flags().StringVar(&taskID, "task-id", "", "Task ID to update (defaults to the active task when --task-status is set)")
	cmd.Flags().StringVar(&taskStatus, "task-status", "", "Set task status: open|in_progress|done")
	return cmd
}
