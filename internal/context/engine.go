package ctxengine

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/config"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/resolver"
	"github.com/sergpolozov/agentbridge/internal/storage"
	"github.com/sergpolozov/agentbridge/internal/syncer"
)

type levelBudget struct {
	maxActions int
	maxTasks   int
	maxDecs    int
	maxErrors  int
	maxChars   int
	maxTokens  int
}

func budgetFor(level model.DetailLevel) levelBudget {
	switch level {
	case model.DetailMinimal:
		return levelBudget{maxActions: 3, maxTasks: 3, maxDecs: 3, maxErrors: 2, maxChars: 2500, maxTokens: 500}
	case model.DetailDetailed:
		return levelBudget{maxActions: 25, maxTasks: 20, maxDecs: 20, maxErrors: 15, maxChars: 24000, maxTokens: 4000}
	case model.DetailFull:
		return levelBudget{maxActions: 60, maxTasks: 100, maxDecs: 100, maxErrors: 30, maxChars: 64000, maxTokens: 12000}
	default:
		return levelBudget{maxActions: 10, maxTasks: 8, maxDecs: 8, maxErrors: 5, maxChars: 8000, maxTokens: 1500}
	}
}

// ParseDetailLevel normalizes a string into a valid DetailLevel.
func ParseDetailLevel(s string) model.DetailLevel {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "minimal":
		return model.DetailMinimal
	case "detailed":
		return model.DetailDetailed
	case "full":
		return model.DetailFull
	default:
		return model.DetailStandard
	}
}

// BuildContextPack synthesizes an up-to-date ContextPack for project.
func BuildContextPack(
	cfg config.Config,
	store *storage.Store,
	db *index.DB,
	project model.Project,
	level model.DetailLevel,
	includeGlobal bool,
	autoSync bool,
) (model.ContextPack, error) {
	return BuildContextPackSince(cfg, store, db, project, level, includeGlobal, autoSync, 0, "")
}

// BuildContextPackSince builds a full pack or a compact delta against a stable revision.
func BuildContextPackSince(
	cfg config.Config,
	store *storage.Store,
	db *index.DB,
	project model.Project,
	level model.DetailLevel,
	includeGlobal bool,
	autoSync bool,
	maxTokens int,
	since string,
) (model.ContextPack, error) {
	return BuildContextPackWithRole(cfg, store, db, project, level, includeGlobal, autoSync, maxTokens, since, "")
}

// BuildContextPackWithRole builds a context pack optionally tailored for a user-defined role in ROLES.md.
func BuildContextPackWithRole(
	cfg config.Config,
	store *storage.Store,
	db *index.DB,
	project model.Project,
	level model.DetailLevel,
	includeGlobal bool,
	autoSync bool,
	maxTokens int,
	since string,
	role string,
) (model.ContextPack, error) {
	if level == "" {
		level = model.DetailStandard
	}
	b := budgetFor(level)
	if maxTokens > 0 {
		b.maxTokens = maxTokens
	}

	pack := model.ContextPack{
		ProjectID:             project.ID,
		ProjectName:           project.Name,
		CanonicalPath:         project.CanonicalPath,
		ProjectOutputGuidance: projectOutputGuidance(project.CanonicalPath),
		DetailLevel:           level,
		MaxTokens:             b.maxTokens,
		TokenEstimateMethod:   "Unicode characters divided by 3 (heuristic; provider usage unavailable)",
		GeneratedAt:           time.Now().UTC(),
		GitState:              resolver.GitSnapshot(project.CanonicalPath),
	}

	// Self-heal interrupted multi-file state updates before reading project
	// files, so any harness always sees a consistent state after a crash.
	if recovered, err := store.RecoverProjectTransactions(project.ID); err != nil {
		pack.Warnings = append(pack.Warnings, fmt.Sprintf("crash recovery warning: %v", err))
	} else if recovered > 0 {
		pack.Contradictions = append(pack.Contradictions, fmt.Sprintf("Recovered %d interrupted state update(s) from crash journal(s); project files are consistent again.", recovered))
	}

	if autoSync && cfg.Sync.AutoSyncOnContext {
		stats, err := syncer.SyncProject(cfg, store, db, project)
		if err != nil {
			pack.Warnings = append(pack.Warnings, fmt.Sprintf("auto-sync warning: %v", err))
		} else {
			pack.Warnings = append(pack.Warnings, stats.Warnings...)
		}
	}

	goalMD, _ := store.ReadProjectFile(project.ID, "GOAL.md")
	pack.Goal = trimSection(goalMD, 1500)
	stateMD, _ := store.ReadProjectFile(project.ID, "STATE.md")
	pack.ActualState = trimSection(stateMD, 1500)
	handoffMD, _ := store.ReadProjectFile(project.ID, "HANDOFF.md")

	if roles, err := store.ReadRoles(project.ID); err == nil && len(roles) > 0 {
		for _, r := range roles {
			pack.AvailableRoles = append(pack.AvailableRoles, r.Name)
			if role != "" && strings.EqualFold(r.Name, strings.TrimSpace(role)) {
				pack.ActiveRole = r.Name
				pack.RoleInstructions = trimSection(r.Instructions, 1500)
			}
		}
		if role != "" && pack.ActiveRole == "" {
			pack.ActiveRole = strings.TrimSpace(role)
			pack.Warnings = append(pack.Warnings, fmt.Sprintf("role %q not found in ROLES.md", role))
		}
	} else if role != "" {
		pack.ActiveRole = strings.TrimSpace(role)
	}

	decisions, _ := store.ListDecisions(project.ID)
	for i, d := range decisions {
		if i >= b.maxDecs {
			pack.BudgetTruncated = true
			break
		}
		pack.ConfirmedDecisions = append(pack.ConfirmedDecisions, fmt.Sprintf("[%s] %s: %s (source: %s)", d.Status, d.Title, truncate(d.Decision, 200), d.Provenance.Source))
		pack.SourceRefs = appendUnique(pack.SourceRefs, d.FilePath)
	}

	memories, _ := store.ListMemories(project.ID)
	for _, m := range memories {
		if m.Category == "project_instruction" || m.Category == "workspace_rule" || m.Category == "constraint" {
			pack.Constraints = append(pack.Constraints, fmt.Sprintf("%s (%s): %s", m.Title, m.Provenance.Agent, truncate(m.Content, 300)))
			pack.SourceRefs = appendUnique(pack.SourceRefs, m.Provenance.Source)
		}
	}

	tasks, _ := store.ListTasks(project.ID)
	if pack.ActiveRole != "" {
		sort.SliceStable(tasks, func(i, j int) bool {
			mi := strings.EqualFold(tasks[i].Role, pack.ActiveRole)
			mj := strings.EqualFold(tasks[j].Role, pack.ActiveRole)
			return mi && !mj
		})
	}
	var firstOpenTask string
	for _, t := range tasks {
		if t.Status == "done" {
			continue
		}
		if firstOpenTask == "" {
			firstOpenTask = fmt.Sprintf("[%s] %s (%s)", t.ID, t.Title, t.Status)
		}
		if len(pack.OpenTasks) < b.maxTasks {
			pack.OpenTasks = append(pack.OpenTasks, fmt.Sprintf("- [%s] %s (%s)", t.ID, t.Title, t.Status))
		} else {
			pack.BudgetTruncated = true
		}
	}

	events, _ := store.ReadEvents(project.ID, 300)
	var lastEventTS time.Time
	var latestUserRequestTS time.Time
	haveLatestUserRequest := false
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.Timestamp.After(lastEventTS) {
			lastEventTS = ev.Timestamp
		}
		switch ev.Type {
		case model.EventUserMessage:
			if isTranscriptWrapper(ev.Content) || isContinuationNudge(ev.Content) || strings.TrimSpace(ev.Content) == "" {
				continue
			}
			// Import append order can differ from message time when an older
			// harness session is discovered after a newer one. Pick by timestamp;
			// reverse traversal makes the last appended event win timestamp ties.
			if !haveLatestUserRequest || ev.Timestamp.After(latestUserRequestTS) {
				haveLatestUserRequest = true
				latestUserRequestTS = ev.Timestamp
				pack.LatestUserRequest = truncate(ev.Content, 500)
				pack.SourceRefs = appendUnique(pack.SourceRefs, ev.Provenance.Source)
			}
		case model.EventAgentMessage, model.EventToolCall, model.EventFileChange:
			if len(pack.RecentActions) < b.maxActions {
				pack.RecentActions = append(pack.RecentActions, fmt.Sprintf("[%s/%s] %s: %s", ev.Agent, ev.Type, ev.Title, truncate(ev.Content, 160)))
				pack.SourceRefs = appendUnique(pack.SourceRefs, ev.Provenance.Source)
			}
		case model.EventTestResult, model.EventCommandResult:
			lower := strings.ToLower(ev.Title + " " + ev.Content)
			if strings.Contains(lower, "test") || strings.Contains(lower, "pass") || strings.Contains(lower, "fail") {
				if len(pack.TestResults) < b.maxErrors {
					pack.TestResults = append(pack.TestResults, fmt.Sprintf("[%s] %s: %s", ev.Agent, ev.Title, truncate(ev.Content, 200)))
				}
			}
		case model.EventError:
			if len(pack.ErrorsAndFailures) < b.maxErrors {
				pack.ErrorsAndFailures = append(pack.ErrorsAndFailures, fmt.Sprintf("[%s] %s: %s", ev.Agent, ev.Title, truncate(ev.Content, 200)))
			}
		}
	}

	// Detect contradictions / crash-recovery signals. STATE.md is a cached
	// summary that another harness may not have refreshed after its Git edits.
	// The live Git snapshot is authoritative and the mismatch must be explicit
	// in every context pack so a returning harness does not trust stale state.
	if pack.GitState.IsRepo {
		if branch, head, ok := recordedGitRevision(stateMD); ok && (branch != pack.GitState.Branch || head != pack.GitState.HeadSHA) {
			pack.Contradictions = append(pack.Contradictions, fmt.Sprintf("STATE.md records Git branch `%s` at `%s`, but live Git is `%s` at `%s`; live Git takes precedence.", branch, head, pack.GitState.Branch, pack.GitState.HeadSHA))
		}
		if dirty, ok := recordedDirtyCount(stateMD); ok && dirty != len(pack.GitState.DirtyFiles) {
			pack.Contradictions = append(pack.Contradictions, fmt.Sprintf("STATE.md records %d dirty paths, but live Git reports %d; live Git takes precedence.", dirty, len(pack.GitState.DirtyFiles)))
		}
	}
	if strings.Contains(handoffMD, "No manual handoff created yet") && len(events) > 0 {
		pack.Contradictions = append(pack.Contradictions, "No manual HANDOFF.md found; context recovered automatically from imported session history, memory, and live git state.")
	}

	pack.NextStep = extractNextStep(handoffMD, firstOpenTask)
	if pack.NextStep == "Review STATE.md and TASKS.md, verify git status, and proceed." && pack.LatestUserRequest != "" {
		pack.NextStep = "Resume the latest substantive user request: " + truncate(pack.LatestUserRequest, 240)
	}

	if includeGlobal || project.IncludeGlobal {
		if gm, err := store.ReadGlobalMemory(); err == nil {
			pack.GlobalMemory = gm
		}
	}
	components, revision, revErr := projectRevision(store, project, pack.GitState)
	if revErr != nil {
		pack.Warnings = append(pack.Warnings, "revision warning: "+revErr.Error())
	} else {
		pack.Revision = revision
		if since != "" {
			pack.Since = since
			var previous map[string]string
			var found bool
			if db != nil {
				previous, found, revErr = db.LoadRevision(project.ID, since)
			}
			if revErr != nil {
				pack.Warnings = append(pack.Warnings, "revision lookup warning: "+revErr.Error())
			}
			if !found {
				pack.Warnings = append(pack.Warnings, "requested revision is unknown or expired; returning full context")
			} else if since == revision {
				pack.NoChanges = true
				clearContextPayload(&pack)
			} else {
				for component := range components {
					if previous[component] != components[component] {
						pack.Changes = append(pack.Changes, component)
					}
				}
				sort.Strings(pack.Changes)
				filterChangedComponents(&pack)
			}
		}
		if db != nil {
			if err := db.SaveRevision(project.ID, revision, components); err != nil {
				pack.Warnings = append(pack.Warnings, "revision save warning: "+err.Error())
			}
		}
	}
	pack.EstimatedTokens = EstimateTokens(FormatMarkdownWithBudget(pack, pack.MaxTokens))

	return pack, nil
}

func isTranscriptWrapper(content string) bool {
	content = strings.ToLower(strings.TrimSpace(content))
	return strings.HasPrefix(content, "the following is the codex agent history") ||
		strings.HasPrefix(content, "the following is the assistant history") ||
		strings.HasPrefix(content, "<codex_internal_context") ||
		strings.HasPrefix(content, "<environment_context>") ||
		strings.HasPrefix(content, "# agents.md instructions for ") ||
		strings.HasPrefix(content, "# agents.md —") ||
		strings.HasPrefix(content, "# files pasted by the user:")
}

// isContinuationNudge identifies short prompts that refer to existing work
// rather than replacing it. Keeping them out of LatestUserRequest lets a new
// harness recover the last actual task after the user says "continue".
func isContinuationNudge(content string) bool {
	content = strings.ToLower(strings.TrimSpace(content))
	content = strings.Trim(content, " .,!?:;\t\r\n")
	// Users often add a pointer such as "there was another task" when switching
	// back to an earlier thread. It still refers to existing work; the phrase
	// does not identify a new task by itself.
	if strings.HasPrefix(content, "продолжай,") && strings.Contains(content, "друг") && strings.Contains(content, "задач") && !strings.Contains(content, ":") {
		return true
	}
	if strings.HasPrefix(content, "continue,") && strings.Contains(content, "another task") && !strings.Contains(content, ":") {
		return true
	}
	switch content {
	case "продолжай", "продолжить", "дальше", "продолжай работу", "продолжи", "поехали",
		"continue", "continue working", "keep going", "go on", "proceed", "resume", "pick up where you left off":
		return true
	default:
		return false
	}
}

func extractNextStep(handoffMD, firstOpenTask string) string {
	for _, marker := range []string{"## Next Step", "## Next Concrete Step"} {
		if idx := strings.Index(handoffMD, marker); idx >= 0 {
			rest := strings.TrimSpace(handoffMD[idx+len(marker):])
			if nextH := strings.Index(rest, "\n## "); nextH >= 0 {
				rest = rest[:nextH]
			}
			if s := strings.TrimSpace(rest); s != "" {
				return s
			}
		}
	}
	if firstOpenTask != "" {
		return "Continue open task: " + firstOpenTask
	}
	return "Review STATE.md and TASKS.md, verify git status, and proceed."
}

func trimSection(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

func truncate(s string, max int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

func appendUnique(slice []string, item string) []string {
	if item == "" {
		return slice
	}
	for _, s := range slice {
		if s == item {
			return slice
		}
	}
	if len(slice) >= 25 {
		return slice
	}
	return append(slice, item)
}
