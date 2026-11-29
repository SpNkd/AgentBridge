package iteration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/config"
	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/resolver"
	"github.com/sergpolozov/agentbridge/internal/security"
	"github.com/sergpolozov/agentbridge/internal/storage"
	"github.com/sergpolozov/agentbridge/internal/syncer"
)

// Delta contains only human-authored semantic changes. All other checkpoint
// facts are gathered from project storage, imported sessions and Git.
type Delta struct {
	Completed  []string
	Decisions  []string
	Remaining  []string
	Blockers   []string
	TaskID     string
	TaskStatus string
}

type Result struct {
	ProjectID                    string   `json:"project_id"`
	Revision                     string   `json:"revision"`
	Checkpoint                   string   `json:"checkpoint"`
	ChangedFiles                 []string `json:"changed_files"`
	DiffStat                     string   `json:"diff_stat,omitempty"`
	SessionsMatched              int      `json:"sessions_matched"`
	MatchedSessions              []string `json:"matched_sessions,omitempty"`
	EventsImported               int      `json:"events_imported"`
	PreviousTasks                []string `json:"previous_tasks,omitempty"`
	PreviousDecisions            []string `json:"previous_decisions,omitempty"`
	SemanticDeltaBytes           int      `json:"semantic_delta_bytes"`
	SemanticDeltaEstimatedTokens int      `json:"semantic_delta_estimated_tokens"`
	ObservedTests                []string `json:"observed_tests,omitempty"`
	Warnings                     []string `json:"warnings,omitempty"`
}

// Finish gathers verified facts and atomically persists the user delta, task
// state, checkpoint, STATE, and HANDOFF. Replaying an identical delta is safe.
func Finish(cfg config.Config, store *storage.Store, db *index.DB, project model.Project, delta Delta) (Result, error) {
	var result Result
	result.ProjectID = project.ID
	delta.Completed = clean(delta.Completed)
	delta.Decisions = clean(delta.Decisions)
	delta.Remaining = clean(delta.Remaining)
	delta.Blockers = clean(delta.Blockers)
	if len(delta.Completed)+len(delta.Decisions)+len(delta.Remaining)+len(delta.Blockers) == 0 && delta.TaskStatus == "" {
		return result, fmt.Errorf("provide at least one semantic delta field")
	}
	if delta.TaskStatus != "" && delta.TaskStatus != "open" && delta.TaskStatus != "in_progress" && delta.TaskStatus != "done" {
		return result, fmt.Errorf("task status must be open, in_progress, or done")
	}

	stats, err := syncer.SyncProject(cfg, store, db, project)
	if err != nil {
		result.Warnings = append(result.Warnings, "session sync: "+err.Error())
	}
	result.SessionsMatched, result.EventsImported = stats.SessionsMatched, stats.EventsImported
	result.MatchedSessions = append([]string(nil), stats.MatchedSessions...)
	result.Warnings = append(result.Warnings, stats.Warnings...)
	git := resolver.GitSnapshot(project.CanonicalPath)
	result.ChangedFiles = git.DirtyFiles
	result.DiffStat = gitDiffStat(project.CanonicalPath)
	pack, err := ctxengine.BuildContextPackSince(cfg, store, db, project, model.DetailStandard, false, false, 0, "")
	if err != nil {
		return result, err
	}
	result.Revision = pack.Revision
	if tasks, e := store.ListTasks(project.ID); e == nil {
		for _, task := range tasks {
			result.PreviousTasks = append(result.PreviousTasks, fmt.Sprintf("%s (%s): %s", task.ID, task.Status, task.Title))
		}
	} else {
		result.Warnings = append(result.Warnings, "previous task list: "+e.Error())
	}
	if decisions, e := store.ListDecisions(project.ID); e == nil {
		for _, decision := range decisions {
			result.PreviousDecisions = append(result.PreviousDecisions, fmt.Sprintf("%s: %s", decision.ID, decision.Title))
		}
	} else {
		result.Warnings = append(result.Warnings, "previous decisions: "+e.Error())
	}
	if raw, e := json.Marshal(struct {
		Completed, Decisions, Remaining, Blockers []string
		TaskID, TaskStatus                        string
	}{delta.Completed, delta.Decisions, delta.Remaining, delta.Blockers, delta.TaskID, delta.TaskStatus}); e == nil {
		result.SemanticDeltaBytes = len(raw)
		result.SemanticDeltaEstimatedTokens = ctxengine.EstimateTokens(string(raw))
	}

	decisionFiles := map[string][]byte{}
	for _, decision := range delta.Decisions {
		id := shortID(decision)
		title := firstLine(decision)
		body := fmt.Sprintf("---\nid: decision-%s\nstatus: accepted\nsource: agentbridge:finish\nagent: manual\ntimestamp: %s\nconfidence: confirmed\n---\n\n# Decision: %s\n\n## Decision\n%s\n", id, time.Now().UTC().Format(time.RFC3339), title, decision)
		decisionFiles[filepath.Join("decisions", "iteration-"+id+".md")] = []byte(body)
	}
	tasksMD, err := store.ReadProjectFile(project.ID, "TASKS.md")
	if err != nil {
		return result, err
	}
	tasksMD, err = updateTasks(tasksMD, delta)
	if err != nil {
		return result, err
	}
	stateMD, err := renderState(store, project, stats, pack, git, result.DiffStat)
	if err != nil {
		return result, err
	}
	checkpointKey := shortID(fmt.Sprintf("%s|%v|%v|%v|%v|%s|%s", project.ID, delta.Completed, delta.Decisions, delta.Remaining, delta.Blockers, delta.TaskID, delta.TaskStatus))
	checkpointRel := filepath.Join("checkpoints", "iteration-"+checkpointKey+".md")
	result.Checkpoint = filepath.Join(store.ProjectDir(project.ID), checkpointRel)
	result.ObservedTests = observedTests(store, project.ID)
	checkpoint := renderCheckpoint(project, pack, git, stats, delta, result, checkpointKey)
	if _, readErr := store.ReadProjectFile(project.ID, checkpointRel); readErr == nil {
		return result, nil
	}
	handoff := renderHandoff(project, pack, delta, checkpointKey)
	files := map[string][]byte{"TASKS.md": []byte(tasksMD), "STATE.md": []byte(stateMD), "HANDOFF.md": []byte(handoff), checkpointRel: []byte(checkpoint)}
	for name, data := range decisionFiles {
		files[name] = data
	}
	if err := store.ApplyProjectTransaction(project.ID, files); err != nil {
		return result, err
	}
	if db != nil {
		if _, err := db.RebuildProject(store, project.ID); err != nil {
			result.Warnings = append(result.Warnings, "index rebuild: "+err.Error())
		}
	}
	return result, nil
}

func clean(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v != "" {
			v, _ = security.RedactSecrets(v)
			out = append(out, v)
		}
	}
	return out
}
func shortID(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:8]) }
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	line = strings.TrimSpace(line)
	if len(line) > 80 {
		line = line[:80]
	}
	return line
}

func gitDiffStat(root string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "diff", "--stat")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

var taskLine = regexp.MustCompile(`^\s*-\s+\[([ xX~])\]\s+\[([^\]]+)\]\s+(.+)$`)

func updateTasks(raw string, delta Delta) (string, error) {
	if strings.TrimSpace(raw) == "" {
		raw = "# Tasks\n\n"
	}
	updates := map[string]model.TaskItem{}
	for _, title := range delta.Remaining {
		id := "t-" + shortID(title)
		updates[id] = model.TaskItem{ID: id, Title: title, Status: "open"}
	}
	for _, blocker := range delta.Blockers {
		title := "Resolve blocker: " + blocker
		id := "t-" + shortID(title)
		updates[id] = model.TaskItem{ID: id, Title: title, Status: "open", Priority: "high"}
	}
	if delta.TaskID != "" && delta.TaskStatus != "" {
		title := delta.TaskID
		for _, line := range strings.Split(raw, "\n") {
			match := taskLine.FindStringSubmatch(line)
			if len(match) == 4 && match[2] == delta.TaskID {
				title = strings.TrimSpace(match[3])
				break
			}
		}
		updates[delta.TaskID] = model.TaskItem{ID: delta.TaskID, Title: title, Status: delta.TaskStatus}
	}
	if delta.TaskID == "" && delta.TaskStatus != "" {
		for _, line := range strings.Split(raw, "\n") {
			match := taskLine.FindStringSubmatch(line)
			if len(match) == 4 && match[1] == "~" {
				updates[match[2]] = model.TaskItem{ID: match[2], Title: strings.TrimSpace(match[3]), Status: delta.TaskStatus}
				break
			}
		}
	}
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	for id, item := range updates {
		box := " "
		if item.Status == "in_progress" {
			box = "~"
		}
		if item.Status == "done" {
			box = "x"
		}
		line := fmt.Sprintf("- [%s] [%s] %s", box, id, item.Title)
		if item.Priority != "" {
			line += fmt.Sprintf(" (priority: %s)", item.Priority)
		}
		found := false
		for i, old := range lines {
			if strings.Contains(old, "["+id+"]") {
				lines[i] = line
				found = true
				break
			}
		}
		if !found {
			lines = append(lines, line)
		}
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n", nil
}

func renderState(store *storage.Store, p model.Project, syncStats syncer.SyncStats, pack model.ContextPack, git model.GitSnapshot, diff string) (string, error) {
	old, err := store.ReadProjectFile(p.ID, "STATE.md")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# State — %s\n\n- Last Updated: %s\n- Canonical Path: `%s`\n- Memory Revision Before Update: `%s`\n", p.Name, time.Now().UTC().Format(time.RFC3339), p.CanonicalPath, pack.Revision)
	if git.IsRepo {
		fmt.Fprintf(&b, "- Git: `%s` at `%s`; %d dirty paths\n", git.Branch, git.HeadSHA, len(git.DirtyFiles))
	}
	fmt.Fprintf(&b, "- Import: %d sessions matched; %d new events\n", syncStats.SessionsMatched, syncStats.EventsImported)
	if strings.TrimSpace(diff) != "" {
		fmt.Fprintf(&b, "- Tracked diff stat: %s\n", strings.ReplaceAll(diff, "\n", "; "))
	}
	if idx := strings.Index(old, "\n## Notes\n"); idx >= 0 {
		b.WriteString(old[idx:])
	}
	return b.String(), nil
}

func renderCheckpoint(p model.Project, pack model.ContextPack, git model.GitSnapshot, syncStats syncer.SyncStats, d Delta, result Result, key string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Iteration update — %s\n\n- Delta key: `%s`\n- Recorded: %s\n- Project: %s (`%s`)\n- Memory revision before update: `%s`\n- Git: branch `%s`, HEAD `%s`, %d dirty paths\n- Import this run: %d sessions, %d new events\n- Semantic delta: %d bytes, ~%d tokens (Unicode characters/3 heuristic)\n", p.Name, key, time.Now().UTC().Format(time.RFC3339), p.Name, p.ID, pack.Revision, git.Branch, git.HeadSHA, len(git.DirtyFiles), result.SessionsMatched, result.EventsImported, result.SemanticDeltaBytes, result.SemanticDeltaEstimatedTokens)
	if result.DiffStat != "" {
		fmt.Fprintf(&b, "- Diff stat: %s\n", strings.ReplaceAll(result.DiffStat, "\n", "; "))
	}
	write := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n## %s\n", title)
		for _, item := range items {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	write("Matched session IDs", result.MatchedSessions)
	write("Previous tasks", result.PreviousTasks)
	write("Previous decisions", result.PreviousDecisions)
	write("Completed", d.Completed)
	write("Decisions", d.Decisions)
	write("Remaining", d.Remaining)
	write("Blockers", d.Blockers)
	if len(result.ObservedTests) == 0 {
		b.WriteString("\n## Verification\n- No test result was confirmed by imported session events during this update; test status is unverified.\n")
	} else {
		write("Imported verification events", result.ObservedTests)
	}
	return b.String()
}
func renderHandoff(p model.Project, pack model.ContextPack, d Delta, key string) string {
	next := "Continue the current open task using the latest shared project state."
	if len(d.Remaining) > 0 {
		next = d.Remaining[0]
	} else if pack.NextStep != "" {
		next = pack.NextStep
	}
	return fmt.Sprintf("# Current Shared State — %s\n\nThis file is a convenience summary. Recovery does not require it; use the current AgentBridge revision and imported project history.\n\n- Project: `%s`\n- Iteration record: `checkpoints/iteration-%s.md`\n- Next: %s\n", p.Name, p.ID, key, next)
}
func observedTests(store *storage.Store, projectID string) []string {
	if store == nil {
		return nil
	}
	events, err := store.ReadEvents(projectID, 500)
	if err != nil {
		return nil
	}
	var found []string
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.Type != model.EventTestResult && ev.Type != model.EventCommandResult {
			continue
		}
		lower := strings.ToLower(ev.Title + " " + ev.Content)
		if strings.Contains(lower, "test") || strings.Contains(lower, "vet") || strings.Contains(lower, "pass") || strings.Contains(lower, "fail") {
			status := "reported"
			if strings.Contains(lower, "pass") || strings.Contains(lower, "ok ") {
				status = "observed"
			}
			found = append(found, fmt.Sprintf("%s: %s (%s)", status, ev.Title, strings.TrimSpace(ev.Content)))
			if len(found) >= 10 {
				break
			}
		}
	}
	return found
}
