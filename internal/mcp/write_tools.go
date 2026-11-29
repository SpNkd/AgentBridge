package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sergpolozov/agentbridge/internal/iteration"
	"github.com/sergpolozov/agentbridge/internal/model"
)

type storeMemoryInput struct {
	ProjectID string `json:"project_id,omitempty"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	Category  string `json:"category,omitempty"`
	Agent     string `json:"agent,omitempty"`
}

type setGoalInput struct {
	ProjectID string `json:"project_id,omitempty"`
	Goal      string `json:"goal"`
}

type recordDecisionInput struct {
	ProjectID string `json:"project_id,omitempty"`
	Title     string `json:"title"`
	Context   string `json:"context,omitempty"`
	Decision  string `json:"decision"`
	Rationale string `json:"rationale,omitempty"`
	Agent     string `json:"agent,omitempty"`
}

type updateTaskInput struct {
	ProjectID string `json:"project_id,omitempty"`
	ID        string `json:"id,omitempty"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Priority  string `json:"priority,omitempty"`
	Role      string `json:"role,omitempty"`
}

type setRoleInput struct {
	ProjectID    string `json:"project_id,omitempty"`
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
}

type createCheckpointInput struct {
	ProjectID string `json:"project_id,omitempty"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
}

type createHandoffInput struct {
	ProjectID     string `json:"project_id,omitempty"`
	Summary       string `json:"summary"`
	NextStep      string `json:"next_step"`
	OpenQuestions string `json:"open_questions,omitempty"`
}

type finishIterationInput struct {
	ProjectID  string `json:"project_id,omitempty"`
	Completed  string `json:"completed,omitempty"`
	Decision   string `json:"decision,omitempty"`
	Remaining  string `json:"remaining,omitempty"`
	Blockers   string `json:"blockers,omitempty"`
	TaskID     string `json:"task_id,omitempty"`
	TaskStatus string `json:"task_status,omitempty"`
}

func lines(value string) []string {
	var out []string
	for _, line := range strings.Split(value, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

func (s *Server) registerWriteTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "finish_iteration", Description: "Record a short semantic delta; AgentBridge collects Git, imports, revision and writes shared state atomically."}, func(ctx context.Context, _ *mcp.CallToolRequest, in finishIterationInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		result, err := iteration.Finish(s.Cfg, s.Store, s.DB, s.Project, iteration.Delta{Completed: lines(in.Completed), Decisions: lines(in.Decision), Remaining: lines(in.Remaining), Blockers: lines(in.Blockers), TaskID: in.TaskID, TaskStatus: in.TaskStatus})
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(result)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "store_memory",
		Description: "Save a durable memory entry with provenance to the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in storeMemoryInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		agent := model.AgentProvider(in.Agent)
		if agent == "" {
			agent = model.ProviderManual
		}
		m, err := s.Store.SaveMemory(s.Project.ID, model.MemoryEntry{
			Title:    in.Title,
			Category: in.Category,
			Content:  in.Content,
			Provenance: model.Provenance{
				Source:     "mcp:store_memory",
				Agent:      agent,
				Timestamp:  time.Now().UTC(),
				Confidence: model.ConfidenceConfirmed,
			},
		})
		if err != nil {
			return nil, nil, err
		}
		_, _ = s.DB.RebuildProject(s.Store, s.Project.ID)
		return textResult(jsonText(m)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "set_goal",
		Description: "Update GOAL.md for the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in setGoalInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		content := fmt.Sprintf("# Goal — %s\n\n_Updated: %s_\n\n%s\n", s.Project.Name, time.Now().UTC().Format(time.RFC3339), strings.TrimSpace(in.Goal))
		if err := s.Store.WriteProjectFile(s.Project.ID, "GOAL.md", content); err != nil {
			return nil, nil, err
		}
		_, _ = s.DB.RebuildProject(s.Store, s.Project.ID)
		return textResult("GOAL.md updated."), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "record_decision",
		Description: "Record an architectural or engineering decision in decisions/.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in recordDecisionInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		agent := model.AgentProvider(in.Agent)
		if agent == "" {
			agent = model.ProviderManual
		}
		d, err := s.Store.SaveDecision(s.Project.ID, model.Decision{
			Title:     in.Title,
			Status:    "accepted",
			Context:   in.Context,
			Decision:  in.Decision,
			Rationale: in.Rationale,
			Provenance: model.Provenance{
				Source:     "mcp:record_decision",
				Agent:      agent,
				Timestamp:  time.Now().UTC(),
				Confidence: model.ConfidenceConfirmed,
			},
		})
		if err != nil {
			return nil, nil, err
		}
		_, _ = s.DB.RebuildProject(s.Store, s.Project.ID)
		return textResult(jsonText(d)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_task",
		Description: "Add or update a task in TASKS.md.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in updateTaskInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		item, err := s.Store.UpsertTask(s.Project.ID, model.TaskItem{
			ID:       in.ID,
			Title:    in.Title,
			Status:   in.Status,
			Priority: in.Priority,
			Role:     in.Role,
		})
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(item)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_checkpoint",
		Description: "Save a point-in-time checkpoint in checkpoints/.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in createCheckpointInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		path, err := s.Store.SaveCheckpoint(s.Project.ID, in.Title, in.Summary, model.Provenance{
			Source:     "mcp:create_checkpoint",
			Agent:      model.ProviderManual,
			Timestamp:  time.Now().UTC(),
			Confidence: model.ConfidenceConfirmed,
		})
		if err != nil {
			return nil, nil, err
		}
		return textResult("Checkpoint saved: " + path), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_handoff",
		Description: "Write a structured HANDOFF.md for the next agent.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in createHandoffInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# Handoff — %s\n\n_Created: %s_\n\n", s.Project.Name, time.Now().UTC().Format(time.RFC3339))
		fmt.Fprintf(&b, "## Summary\n%s\n\n", strings.TrimSpace(in.Summary))
		fmt.Fprintf(&b, "## Next Step\n%s\n\n", strings.TrimSpace(in.NextStep))
		if strings.TrimSpace(in.OpenQuestions) != "" {
			fmt.Fprintf(&b, "## Open Questions\n%s\n", strings.TrimSpace(in.OpenQuestions))
		}
		if err := s.Store.WriteProjectFile(s.Project.ID, "HANDOFF.md", b.String()); err != nil {
			return nil, nil, err
		}
		_, _ = s.DB.RebuildProject(s.Store, s.Project.ID)
		return textResult("HANDOFF.md updated."), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "set_role",
		Description: "Define or update a harness-agnostic role in ROLES.md.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in setRoleInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		entry, err := s.Store.UpsertRole(s.Project.ID, in.Name, in.Instructions)
		if err != nil {
			return nil, nil, err
		}
		_, _ = s.DB.RebuildProject(s.Store, s.Project.ID)
		return textResult(jsonText(entry)), nil, nil
	})
}
