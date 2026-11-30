package model

import "time"

// AgentProvider identifies a supported AI coding agent.
type AgentProvider string

const (
	ProviderClaude      AgentProvider = "claude"
	ProviderCodex       AgentProvider = "codex"
	ProviderGemini      AgentProvider = "gemini"
	ProviderAntigravity AgentProvider = "antigravity"
	ProviderOpenCode    AgentProvider = "opencode"
	ProviderManual      AgentProvider = "manual"
)

// Confidence describes how trustworthy a memory or state entry is.
type Confidence string

const (
	ConfidenceConfirmed Confidence = "confirmed"
	ConfidenceObserved  Confidence = "observed"
	ConfidenceInferred  Confidence = "inferred"
)

// Provenance tracks the origin and reliability of every persisted record.
type Provenance struct {
	Source     string        `json:"source" yaml:"source"`
	Agent      AgentProvider `json:"agent" yaml:"agent"`
	SessionID  string        `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	Timestamp  time.Time     `json:"timestamp" yaml:"timestamp"`
	Confidence Confidence    `json:"confidence" yaml:"confidence"`
}

// Project represents an isolated project workspace in ~/.agentbridge/projects/<id>.
type Project struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	CanonicalPath string    `json:"canonical_path"`
	GitRoot       string    `json:"git_root,omitempty"`
	Worktrees     []string  `json:"worktrees,omitempty"`
	Aliases       []string  `json:"aliases,omitempty"`
	IncludeGlobal bool      `json:"include_global,omitempty"`
	Version       int64     `json:"version"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// EventType classifies normalized timeline/session events.
type EventType string

const (
	EventUserMessage    EventType = "user_message"
	EventAgentMessage   EventType = "agent_message"
	EventToolCall       EventType = "tool_call"
	EventToolResult     EventType = "tool_result"
	EventCommandResult  EventType = "command_result"
	EventFileChange     EventType = "file_change"
	EventTestResult     EventType = "test_result"
	EventError          EventType = "error"
	EventDecision       EventType = "decision"
	EventCheckpoint     EventType = "checkpoint"
	EventHandoff        EventType = "handoff"
	EventMemoryImported EventType = "memory_imported"
)

// Event is a normalized, deduplicated record stored in events.jsonl and sessions/*.jsonl.
type Event struct {
	ID         string            `json:"id"`
	ProjectID  string            `json:"project_id"`
	SessionID  string            `json:"session_id"`
	Agent      AgentProvider     `json:"agent"`
	Type       EventType         `json:"type"`
	Title      string            `json:"title,omitempty"`
	Content    string            `json:"content"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	Timestamp  time.Time         `json:"timestamp"`
	Provenance Provenance        `json:"provenance"`
}

// SessionMeta summarizes an imported agent session.
type SessionMeta struct {
	ID           string        `json:"id"`
	ProjectID    string        `json:"project_id"`
	Agent        AgentProvider `json:"agent"`
	SourceFile   string        `json:"source_file"`
	Workspace    string        `json:"workspace"`
	Title        string        `json:"title,omitempty"`
	FirstPrompt  string        `json:"first_prompt,omitempty"`
	LatestPrompt string        `json:"latest_prompt,omitempty"`
	EventCount   int           `json:"event_count"`
	StartedAt    time.Time     `json:"started_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
	ImportedAt   time.Time     `json:"imported_at"`
	Usage        TokenUsage    `json:"usage,omitempty"`
	Model        string        `json:"model,omitempty"`
}

// TokenUsage records provider-reported usage when available.
type TokenUsage struct {
	Input      int64 `json:"input,omitempty"`
	Output     int64 `json:"output,omitempty"`
	Reasoning  int64 `json:"reasoning,omitempty"`
	CacheRead  int64 `json:"cache_read,omitempty"`
	CacheWrite int64 `json:"cache_write,omitempty"`
}

// MemoryEntry represents a long-term knowledge item in memory/.
type MemoryEntry struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Category   string     `json:"category"` // e.g., architecture, convention, bugfix, note, imported
	Content    string     `json:"content"`
	Tags       []string   `json:"tags,omitempty"`
	FilePath   string     `json:"file_path,omitempty"`
	Provenance Provenance `json:"provenance"`
}

// Decision represents an architectural or engineering decision in decisions/.
type Decision struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Status     string     `json:"status"` // accepted, proposed, superseded
	Context    string     `json:"context"`
	Decision   string     `json:"decision"`
	Rationale  string     `json:"rationale"`
	FilePath   string     `json:"file_path,omitempty"`
	Provenance Provenance `json:"provenance"`
}

// TaskItem represents an open or completed task tracked in TASKS.md.
type TaskItem struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Status     string     `json:"status"` // open, in_progress, done, blocked
	Priority   string     `json:"priority,omitempty"`
	Role       string     `json:"role,omitempty"`
	Notes      string     `json:"notes,omitempty"`
	Provenance Provenance `json:"provenance"`
}

// DetailLevel controls Context Pack verbosity and size budget.
type DetailLevel string

const (
	DetailMinimal  DetailLevel = "minimal"
	DetailStandard DetailLevel = "standard"
	DetailDetailed DetailLevel = "detailed"
	DetailFull     DetailLevel = "full"
)

// GitSnapshot captures the current repository state at pack generation time.
type GitSnapshot struct {
	IsRepo            bool     `json:"is_repo"`
	Branch            string   `json:"branch,omitempty"`
	HeadSHA           string   `json:"head_sha,omitempty"`
	DirtyFiles        []string `json:"dirty_files,omitempty"`
	RecentCommit      string   `json:"recent_commit,omitempty"`
	Worktrees         []string `json:"worktrees,omitempty"`
	WorkingTreeDigest string   `json:"working_tree_digest,omitempty"`
}

// ContextPack is the synthesized handoff/continuation package for an agent.
type ContextPack struct {
	ProjectID             string      `json:"project_id"`
	ProjectName           string      `json:"project_name"`
	CanonicalPath         string      `json:"canonical_path"`
	ProjectOutputGuidance string      `json:"project_output_guidance"`
	DetailLevel           DetailLevel `json:"detail_level"`
	Revision              string      `json:"revision,omitempty"`
	Since                 string      `json:"since,omitempty"`
	NoChanges             bool        `json:"no_changes,omitempty"`
	Changes               []string    `json:"changes,omitempty"`
	MaxTokens             int         `json:"max_tokens,omitempty"`
	EstimatedTokens       int         `json:"estimated_tokens,omitempty"`
	TokenEstimateMethod   string      `json:"token_estimate_method,omitempty"`
	GeneratedAt           time.Time   `json:"generated_at"`
	Goal                  string      `json:"goal"`
	ActiveRole            string      `json:"active_role,omitempty"`
	RoleInstructions      string      `json:"role_instructions,omitempty"`
	AvailableRoles        []string    `json:"available_roles,omitempty"`
	LatestUserRequest     string      `json:"latest_user_request,omitempty"`
	ActualState           string      `json:"actual_state"`
	ConfirmedDecisions    []string    `json:"confirmed_decisions,omitempty"`
	Constraints           []string    `json:"constraints,omitempty"`
	OpenTasks             []string    `json:"open_tasks,omitempty"`
	RecentActions         []string    `json:"recent_actions,omitempty"`
	TestResults           []string    `json:"test_results,omitempty"`
	ErrorsAndFailures     []string    `json:"errors_and_failures,omitempty"`
	GitState              GitSnapshot `json:"git_state"`
	Contradictions        []string    `json:"contradictions,omitempty"`
	NextStep              string      `json:"next_step,omitempty"`
	SourceRefs            []string    `json:"source_refs,omitempty"`
	GlobalMemory          []string    `json:"global_memory,omitempty"`
	Warnings              []string    `json:"warnings,omitempty"`
	BudgetTruncated       bool        `json:"budget_truncated,omitempty"`
}

// SearchHit represents a single search result from FTS5 or file fallback.
type SearchHit struct {
	ProjectID  string        `json:"project_id"`
	Kind       string        `json:"kind"` // event, memory, decision, task, handoff
	Title      string        `json:"title"`
	Snippet    string        `json:"snippet"`
	Agent      AgentProvider `json:"agent"`
	SessionID  string        `json:"session_id,omitempty"`
	Timestamp  string        `json:"timestamp"`
	SourcePath string        `json:"source_path"`
	Score      float64       `json:"score,omitempty"`
}
