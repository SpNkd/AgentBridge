package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sergpolozov/agentbridge/internal/config"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

func TestMCPProjectBinding(t *testing.T) {
	srv := &Server{
		Project: model.Project{
			ID:            "agentbridge-1234",
			Name:          "AgentBridge",
			CanonicalPath: "/tmp/agentbridge",
		},
		ReadOnly: true,
	}

	if err := srv.validateProjectID(""); err != nil {
		t.Fatalf("empty project_id should default to bound project: %v", err)
	}
	if err := srv.validateProjectID("agentbridge-1234"); err != nil {
		t.Fatalf("matching project_id should succeed: %v", err)
	}
	if err := srv.validateProjectID("other-project-9999"); err == nil {
		t.Fatalf("expected error when model passes arbitrary mismatched project_id")
	}
}

func TestAdvertisedSchemaMetrics(t *testing.T) {
	metrics, err := MeasureToolSchemas()
	if err != nil {
		t.Fatal(err)
	}
	if metrics.ToolCount < 10 || metrics.TotalBytes <= 0 || metrics.DescriptionBytes <= 0 {
		t.Fatalf("unexpected MCP schema metrics: %+v", metrics)
	}
}

func TestMCPJSONRPCRoundTrip(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "agentbridge-test", Name: "test", CanonicalPath: home})
	if err != nil {
		t.Fatal(err)
	}
	db, err := index.Open(t.TempDir() + "/index.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	server := &Server{Cfg: config.Default(), Store: store, DB: db, Project: project, ReadOnly: true}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.run(context.Background(), serverTransport) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_current_goal", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected tool response content")
	}
	denied, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_current_goal", Arguments: map[string]any{"project_id": "other"}})
	if err != nil {
		t.Fatal(err)
	}
	if !denied.IsError || len(denied.Content) == 0 || !strings.Contains(denied.Content[0].(*mcp.TextContent).Text, "access denied") {
		t.Fatalf("expected project binding error response, got %+v", denied)
	}
}

func TestMCPWriteToolsRoundTrip(t *testing.T) {
	home := t.TempDir()
	store := storage.NewStore(home, true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "agentbridge-write", Name: "write-test", CanonicalPath: home})
	if err != nil {
		t.Fatal(err)
	}
	db, err := index.Open(t.TempDir() + "/index.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	server := &Server{Cfg: config.Default(), Store: store, DB: db, Project: project, ReadOnly: false}
	go func() { _ = server.run(context.Background(), serverTransport) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-writer", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "set_goal",
		Arguments: map[string]any{"goal": "Verify write tools over MCP JSON-RPC"},
	})
	if err != nil || res.IsError {
		t.Fatalf("set_goal failed: err=%v res=%+v", err, res)
	}

	goal, err := store.ReadProjectFile(project.ID, "GOAL.md")
	if err != nil || !strings.Contains(goal, "Verify write tools over MCP JSON-RPC") {
		t.Fatalf("expected GOAL.md to contain updated goal, got %q (err=%v)", goal, err)
	}

	memRes, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "store_memory",
		Arguments: map[string]any{"title": "MCP Write Verified", "content": "Write tools work via JSON-RPC", "category": "test"},
	})
	if err != nil || memRes.IsError {
		t.Fatalf("store_memory failed: err=%v res=%+v", err, memRes)
	}
	mems, err := store.ListMemories(project.ID)
	if err != nil || len(mems) != 1 || mems[0].Title != "MCP Write Verified" {
		t.Fatalf("expected 1 stored memory, got %+v (err=%v)", mems, err)
	}
}
