package mcpserver

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type SchemaMetrics struct {
	ToolCount        int `json:"tool_count"`
	TotalBytes       int `json:"total_bytes"`
	DescriptionBytes int `json:"description_bytes"`
}

// MeasureToolSchemas serializes the schemas actually advertised over MCP.
func MeasureToolSchemas() (SchemaMetrics, error) {
	server := mcp.NewServer(&mcp.Implementation{Name: "agentbridge", Version: "0.2.0"}, nil)
	app := &Server{ReadOnly: false}
	app.registerReadTools(server)
	app.registerWriteTools(server)
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		return SchemaMetrics{}, err
	}
	defer serverSession.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "metrics", Version: "0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		return SchemaMetrics{}, err
	}
	defer clientSession.Close()
	result, err := clientSession.ListTools(ctx, nil)
	if err != nil {
		return SchemaMetrics{}, err
	}
	data, err := json.Marshal(result.Tools)
	if err != nil {
		return SchemaMetrics{}, err
	}
	metrics := SchemaMetrics{ToolCount: len(result.Tools), TotalBytes: len(data)}
	for _, tool := range result.Tools {
		metrics.DescriptionBytes += len(tool.Name) + len(tool.Description)
	}
	return metrics, nil
}
