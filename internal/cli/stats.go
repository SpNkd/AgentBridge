package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/mcp"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/spf13/cobra"
)

type packMetric struct {
	Bytes           int  `json:"bytes"`
	EstimatedTokens int  `json:"estimated_tokens"`
	Truncated       bool `json:"truncated,omitempty"`
}
type usageMetric struct {
	Sessions   int   `json:"sessions_with_reported_usage"`
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	Reasoning  int64 `json:"reasoning"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}
type projectStats struct {
	ProjectID                        string                `json:"project_id"`
	Projects                         int                   `json:"projects"`
	Sessions                         int                   `json:"sessions"`
	ImportedHistoryBytes             int64                 `json:"imported_history_bytes"`
	SharedMemoryBytes                int64                 `json:"shared_memory_bytes"`
	ContextPacks                     map[string]packMetric `json:"context_packs"`
	LastHandoffBytes                 int64                 `json:"last_handoff_bytes"`
	LastSemanticDeltaBytes           int                   `json:"last_semantic_delta_bytes,omitempty"`
	LastSemanticDeltaEstimatedTokens int                   `json:"last_semantic_delta_estimated_tokens,omitempty"`
	MCPTools                         int                   `json:"mcp_tools"`
	MCPSchemaBytes                   int                   `json:"mcp_schema_bytes"`
	MCPDescriptionBytes              int                   `json:"mcp_description_bytes"`
	MCPDescriptionEstimatedTokens    int                   `json:"mcp_description_estimated_tokens"`
	ImportWatermarks                 int                   `json:"import_watermarks"`
	IncrementalSourceBytes           int64                 `json:"incremental_source_bytes"`
	Usage                            usageMetric           `json:"usage"`
}

var deltaMetricsLine = regexp.MustCompile(`Semantic delta: ([0-9]+) bytes, ~([0-9]+) tokens`)

func buildProjectStats(env *appEnv, project model.Project) (projectStats, error) {
	projects, err := env.store.ListProjects()
	if err != nil {
		return projectStats{}, err
	}
	result := projectStats{ProjectID: project.ID, Projects: len(projects), ContextPacks: map[string]packMetric{}}
	for _, candidate := range projects {
		sessions, err := env.store.ListSessions(candidate.ID)
		if err != nil {
			continue
		}
		result.Sessions += len(sessions)
		for _, session := range sessions {
			usage := session.Usage
			if usage.Input+usage.Output+usage.Reasoning+usage.CacheRead+usage.CacheWrite > 0 {
				result.Usage.Sessions++
			}
			result.Usage.Input += usage.Input
			result.Usage.Output += usage.Output
			result.Usage.Reasoning += usage.Reasoning
			result.Usage.CacheRead += usage.CacheRead
			result.Usage.CacheWrite += usage.CacheWrite
		}
	}
	projectDir := env.store.ProjectDir(project.ID)
	result.ImportedHistoryBytes = directoryBytes(filepath.Join(projectDir, "sessions"), func(name string) bool { return strings.HasSuffix(name, ".jsonl") })
	result.ImportedHistoryBytes += fileBytes(filepath.Join(projectDir, "events.jsonl"))
	result.SharedMemoryBytes = directoryBytes(filepath.Join(projectDir, "memory"), nil) + directoryBytes(filepath.Join(projectDir, "decisions"), nil)
	for _, name := range []string{"GOAL.md", "STATE.md", "TASKS.md", "HANDOFF.md"} {
		result.SharedMemoryBytes += fileBytes(filepath.Join(projectDir, name))
	}
	result.LastHandoffBytes = fileBytes(filepath.Join(projectDir, "HANDOFF.md"))
	for _, level := range []model.DetailLevel{model.DetailMinimal, model.DetailStandard, model.DetailDetailed, model.DetailFull} {
		pack, err := ctxengine.BuildContextPack(env.cfg, env.store, env.db, project, level, false, false)
		if err != nil {
			return result, err
		}
		text := ctxengine.FormatMarkdown(pack)
		result.ContextPacks[string(level)] = packMetric{Bytes: len([]byte(text)), EstimatedTokens: ctxengine.EstimateTokens(text), Truncated: strings.Contains(text, "Context shortened") || strings.Contains(text, "truncated to level")}
	}
	if count, bytes, err := env.db.ImportProgress(project.ID); err == nil {
		result.ImportWatermarks = count
		result.IncrementalSourceBytes = bytes
	}
	if schema, err := mcpserverMetrics(); err == nil {
		result.MCPTools = schema.ToolCount
		result.MCPSchemaBytes = schema.TotalBytes
		result.MCPDescriptionBytes = schema.DescriptionBytes
		result.MCPDescriptionEstimatedTokens = ctxengine.EstimateTokens(strings.Repeat("x", schema.DescriptionBytes))
	}
	result.LastSemanticDeltaBytes, result.LastSemanticDeltaEstimatedTokens = lastDeltaMetrics(projectDir)
	return result, nil
}

func fileBytes(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
func directoryBytes(root string, include func(string) bool) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if include != nil && !include(entry.Name()) {
			return nil
		}
		total += fileBytes(path)
		return nil
	})
	return total
}
func lastDeltaMetrics(projectDir string) (int, int) {
	entries, err := os.ReadDir(filepath.Join(projectDir, "checkpoints"))
	if err != nil {
		return 0, 0
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "iteration-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(projectDir, "checkpoints", entry.Name()))
		if err != nil {
			continue
		}
		match := deltaMetricsLine.FindStringSubmatch(string(data))
		if len(match) == 3 {
			var bytes, tokens int
			_, _ = fmt.Sscanf(match[1], "%d", &bytes)
			_, _ = fmt.Sscanf(match[2], "%d", &tokens)
			return bytes, tokens
		}
	}
	return 0, 0
}

func mcpserverMetrics() (mcpserver.SchemaMetrics, error) { return mcpserver.MeasureToolSchemas() }

func newStatsCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{Use: "stats", Short: "Measure context, memory, MCP schemas, imports, and reported token usage", RunE: func(cmd *cobra.Command, _ []string) error {
		project, _, err := env.resolveProject(true)
		if err != nil {
			return err
		}
		stats, err := buildProjectStats(env, project)
		if err != nil {
			return err
		}
		if env.asJSON {
			return printJSON(stats)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Projects: %d | Sessions: %d\nImported history: %d bytes | Shared memory: %d bytes\n", stats.Projects, stats.Sessions, stats.ImportedHistoryBytes, stats.SharedMemoryBytes)
		for _, level := range []string{"minimal", "standard", "detailed", "full"} {
			metric := stats.ContextPacks[level]
			fmt.Fprintf(cmd.OutOrStdout(), "Context %-8s %6d bytes ~%d tokens%s\n", level, metric.Bytes, metric.EstimatedTokens, ifTruncated(metric.Truncated))
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Last handoff: %d bytes | Last semantic delta: %d bytes (~%d tokens)\n", stats.LastHandoffBytes, stats.LastSemanticDeltaBytes, stats.LastSemanticDeltaEstimatedTokens)
		fmt.Fprintf(cmd.OutOrStdout(), "MCP schemas: %d tools, %d bytes (%d description bytes, ~%d tokens)\n", stats.MCPTools, stats.MCPSchemaBytes, stats.MCPDescriptionBytes, stats.MCPDescriptionEstimatedTokens)
		fmt.Fprintf(cmd.OutOrStdout(), "Incremental import: %d watermarks, %d source bytes consumed\n", stats.ImportWatermarks, stats.IncrementalSourceBytes)
		fmt.Fprintf(cmd.OutOrStdout(), "Reported usage (%d sessions): input %d, output %d, reasoning %d, cache read %d, cache write %d\n", stats.Usage.Sessions, stats.Usage.Input, stats.Usage.Output, stats.Usage.Reasoning, stats.Usage.CacheRead, stats.Usage.CacheWrite)
		return nil
	}}
}
func ifTruncated(value bool) string {
	if value {
		return " (truncated)"
	}
	return ""
}
