package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sergpolozov/agentbridge/internal/config"
	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

// Server wraps the project-bound MCP stdio server.
type Server struct {
	Cfg      config.Config
	Store    *storage.Store
	DB       *index.DB
	Project  model.Project
	ReadOnly bool
}

// Run starts the MCP server over stdio and blocks until ctx is cancelled or EOF.
func (s *Server) Run(ctx context.Context) error {
	return s.run(ctx, &mcp.StdioTransport{})
}

func (s *Server) run(ctx context.Context, transport mcp.Transport) error {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "agentbridge",
		Version: "0.1.0",
	}, nil)

	s.registerReadTools(srv)
	if !s.ReadOnly {
		s.registerWriteTools(srv)
	}

	return srv.Run(ctx, transport)
}

func (s *Server) validateProjectID(requested string) error {
	if requested != "" && requested != s.Project.ID {
		return fmt.Errorf("access denied: MCP session is strictly bound to project %q, cannot access %q", s.Project.ID, requested)
	}
	return nil
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: text},
		},
	}
}

func jsonText(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"error": %q}`, err.Error())
	}
	return string(b)
}

type getContextInput struct {
	ProjectID     string `json:"project_id,omitempty"`
	Level         string `json:"level,omitempty"`
	MaxTokens     int    `json:"max_tokens,omitempty"`
	Since         string `json:"since,omitempty"`
	Role          string `json:"role,omitempty"`
	Format        string `json:"format,omitempty"`
	IncludeGlobal bool   `json:"include_global,omitempty"`
}

type emptyInput struct {
	ProjectID string `json:"project_id,omitempty"`
}

type limitInput struct {
	ProjectID string `json:"project_id,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type searchInput struct {
	ProjectID string `json:"project_id,omitempty"`
	Query     string `json:"query"`
	Limit     int    `json:"limit,omitempty"`
}

type readSessionInput struct {
	ProjectID string `json:"project_id,omitempty"`
	Agent     string `json:"agent"`
	SessionID string `json:"session_id"`
	Limit     int    `json:"limit,omitempty"`
}

func (s *Server) registerReadTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_project_context",
		Description: "Return the synthesized Context Pack for the bound project (levels: minimal, standard, detailed, full).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in getContextInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		level := ctxengine.ParseDetailLevel(in.Level)
		pack, err := ctxengine.BuildContextPackWithRole(s.Cfg, s.Store, s.DB, s.Project, level, in.IncludeGlobal, true, in.MaxTokens, in.Since, in.Role)
		if err != nil {
			return nil, nil, err
		}
		if strings.EqualFold(in.Format, "json") {
			pack = ctxengine.BoundContextPackJSON(pack, pack.MaxTokens)
			return textResult(jsonText(pack)), nil, nil
		}
		return textResult(ctxengine.FormatMarkdownWithBudget(pack, in.MaxTokens)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_current_goal",
		Description: "Read GOAL.md for the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in emptyInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		goal, err := s.Store.ReadProjectFile(s.Project.ID, "GOAL.md")
		if err != nil {
			return nil, nil, err
		}
		return textResult(goal), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_recent_activity",
		Description: "Return recent normalized timeline events for the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in limitInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 20
		}
		events, err := s.Store.ReadEvents(s.Project.ID, limit)
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(events)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_history",
		Description: "Search imported session events and project history using SQLite FTS5.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		hits, err := s.DB.Search(s.Project.ID, in.Query, "", in.Limit)
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(hits)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_memory",
		Description: "Search long-term memory entries and decisions for the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		hits, err := s.DB.Search(s.Project.ID, in.Query, "memory", in.Limit)
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(hits)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_sessions",
		Description: "List imported agent sessions for the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in limitInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		sessions, err := s.Store.ListSessions(s.Project.ID)
		if err != nil {
			return nil, nil, err
		}
		if in.Limit > 0 && len(sessions) > in.Limit {
			sessions = sessions[:in.Limit]
		}
		return textResult(jsonText(sessions)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "read_session",
		Description: "Read normalized events from a specific imported session.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in readSessionInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		events, err := s.Store.ReadSessionEvents(s.Project.ID, model.AgentProvider(in.Agent), in.SessionID, in.Limit)
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(events)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_tasks",
		Description: "List tasks from TASKS.md for the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in emptyInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		tasks, err := s.Store.ListTasks(s.Project.ID)
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(tasks)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_decisions",
		Description: "List recorded architectural decisions for the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in emptyInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		decs, err := s.Store.ListDecisions(s.Project.ID)
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(decs)), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_roles",
		Description: "List user-defined roles from ROLES.md for the bound project.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in emptyInput) (*mcp.CallToolResult, any, error) {
		if err := s.validateProjectID(in.ProjectID); err != nil {
			return nil, nil, err
		}
		roles, err := s.Store.ReadRoles(s.Project.ID)
		if err != nil {
			return nil, nil, err
		}
		return textResult(jsonText(roles)), nil, nil
	})
}
