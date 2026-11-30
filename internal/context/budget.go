package ctxengine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

func projectRevision(store *storage.Store, project model.Project, git model.GitSnapshot) (map[string]string, string, error) {
	components := make(map[string]string)
	components["project_root"] = project.CanonicalPath
	add := func(name string, value any) error {
		data, err := json.Marshal(value)
		if err == nil {
			components[name] = string(data)
		}
		return err
	}
	for name, file := range map[string]string{"goal": "GOAL.md", "state": "STATE.md", "handoff": "HANDOFF.md"} {
		value, err := store.ReadProjectFile(project.ID, file)
		if err != nil {
			return nil, "", err
		}
		components[name] = value
	}
	if rolesMD, err := store.ReadProjectFile(project.ID, "ROLES.md"); err == nil && rolesMD != "" {
		components["roles"] = rolesMD
	}
	tasks, err := store.ListTasks(project.ID)
	if err != nil {
		return nil, "", err
	}
	if err := add("tasks", tasks); err != nil {
		return nil, "", err
	}
	decisions, err := store.ListDecisions(project.ID)
	if err != nil {
		return nil, "", err
	}
	if err := add("decisions", decisions); err != nil {
		return nil, "", err
	}
	memories, err := store.ListMemories(project.ID)
	if err != nil {
		return nil, "", err
	}
	if err := add("memory", memories); err != nil {
		return nil, "", err
	}
	sessions, err := store.ListSessions(project.ID)
	if err != nil {
		return nil, "", err
	}
	if err := add("sessions", sessions); err != nil {
		return nil, "", err
	}
	if err := add("git", git); err != nil {
		return nil, "", err
	}
	data, err := json.Marshal(components)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	return components, hex.EncodeToString(sum[:8]), nil
}

func clearContextPayload(p *model.ContextPack) {
	p.Goal, p.LatestUserRequest, p.ActualState, p.NextStep = "", "", "", ""
	p.ConfirmedDecisions, p.Constraints, p.OpenTasks = nil, nil, nil
	p.RecentActions, p.TestResults, p.ErrorsAndFailures = nil, nil, nil
	p.Contradictions, p.SourceRefs, p.GlobalMemory = nil, nil, nil
	p.GitState = model.GitSnapshot{}
}

func filterChangedComponents(p *model.ContextPack) {
	changed := make(map[string]bool, len(p.Changes))
	for _, name := range p.Changes {
		changed[name] = true
	}
	if !changed["goal"] {
		p.Goal = ""
	}
	if !changed["state"] && !changed["git"] {
		p.ActualState = ""
		p.GitState = model.GitSnapshot{}
	}
	if !changed["handoff"] && !changed["tasks"] {
		p.NextStep = ""
	}
	if !changed["decisions"] {
		p.ConfirmedDecisions = nil
	}
	if !changed["memory"] {
		p.Constraints = nil
	}
	if !changed["tasks"] {
		p.OpenTasks = nil
	}
	if !changed["sessions"] {
		p.LatestUserRequest, p.RecentActions, p.TestResults, p.ErrorsAndFailures = "", nil, nil, nil
	}
	if len(p.Changes) == 0 {
		p.NoChanges = true
		clearContextPayload(p)
	}
}

// FormatMarkdown renders a ContextPack as structured, token-bounded Markdown.
func FormatMarkdown(p model.ContextPack) string {
	return FormatMarkdownWithBudget(p, p.MaxTokens)
}

// FormatMarkdownWithBudget renders a context pack under a token estimate based
// on Unicode characters/3. This is a heuristic, not provider usage telemetry.
func FormatMarkdownWithBudget(p model.ContextPack, maxTokens int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# AgentBridge Context Pack — %s (`%s`)\n", p.ProjectName, p.ProjectID)
	fmt.Fprintf(&b, "_Level: %s | Revision: `%s`_\n", p.DetailLevel, p.Revision)
	if p.Since != "" {
		if p.NoChanges {
			fmt.Fprintf(&b, "_No memory changes since `%s`._\n\n", p.Since)
		} else {
			fmt.Fprintf(&b, "_Changes since `%s`: %s_\n\n", p.Since, strings.Join(p.Changes, ", "))
		}
	} else {
		b.WriteString("\n")
	}

	writeSec := func(title, body string) {
		if strings.TrimSpace(body) == "" {
			return
		}
		fmt.Fprintf(&b, "## %s\n%s\n\n", title, strings.TrimSpace(body))
	}
	writeList := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "## %s\n", title)
		for _, it := range items {
			if strings.HasPrefix(it, "- ") {
				fmt.Fprintf(&b, "%s\n", it)
			} else {
				fmt.Fprintf(&b, "- %s\n", it)
			}
		}
		b.WriteString("\n")
	}

	writeSec("Current Goal", p.Goal)
	if p.ActiveRole != "" {
		body := p.RoleInstructions
		if body == "" {
			body = fmt.Sprintf("Acting in role `%s` (no instructions defined in ROLES.md yet).", p.ActiveRole)
		}
		writeSec("Active Role: "+p.ActiveRole, body)
	} else if len(p.AvailableRoles) > 0 {
		writeSec("Available Roles", "Defined in ROLES.md: "+strings.Join(p.AvailableRoles, ", "))
	}
	writeSec("Latest User Request", p.LatestUserRequest)
	writeList("Open Tasks", p.OpenTasks)
	writeSec("Project File Placement", p.ProjectOutputGuidance)
	writeList("Constraints & Project Rules", p.Constraints)
	writeList("Errors & Failed Attempts", p.ErrorsAndFailures)
	writeList("Contradictions & Recovery Notices", p.Contradictions)
	writeSec("Actual Project State", p.ActualState)
	if p.GitState.IsRepo {
		var gitLines []string
		gitLines = append(gitLines, fmt.Sprintf("Branch: `%s` (`%s`)", p.GitState.Branch, p.GitState.HeadSHA))
		if p.GitState.RecentCommit != "" {
			gitLines = append(gitLines, "Latest Commit: "+p.GitState.RecentCommit)
		}
		gitLines = append(gitLines, fmt.Sprintf("Dirty Files (%d): %s", len(p.GitState.DirtyFiles), strings.Join(p.GitState.DirtyFiles, ", ")))
		writeList("Git State", gitLines)
	}
	writeList("Confirmed Decisions", p.ConfirmedDecisions)
	writeList("Recent Agent Actions", p.RecentActions)
	writeList("Test Results", p.TestResults)
	writeSec("Next Concrete Step", p.NextStep)
	writeList("Primary Source References", p.SourceRefs)
	writeList("Changes", p.Changes)
	if p.CanonicalPath != "" {
		writeSec("Project Path", "`"+p.CanonicalPath+"`")
	}
	if len(p.GlobalMemory) > 0 {
		writeList("Global User Memory (Explicitly Included)", p.GlobalMemory)
	}

	out := b.String()
	maxChars := budgetFor(p.DetailLevel).maxChars
	if len(out) > maxChars {
		cut := maxChars
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = out[:cut] + "\n\n_[Context Pack truncated to level budget]_\n"
	}
	if maxTokens <= 0 {
		maxTokens = budgetFor(p.DetailLevel).maxTokens
	}
	if EstimateTokens(out) > maxTokens {
		marker := fmt.Sprintf("\n\n_[Context shortened to %d estimated tokens; method: Unicode characters/3. Use --level full or raise --max-tokens for more.]_\n", maxTokens)
		keep := maxTokens*3 - utf8.RuneCountInString(marker)
		if keep < 0 {
			keep = 0
		}
		runes := []rune(out)
		if len(runes) > keep {
			runes = runes[:keep]
		}
		out = string(runes) + marker
	}
	return out
}

// EstimateTokens estimates tokens using Unicode character count divided by 3.
func EstimateTokens(s string) int {
	return (utf8.RuneCountInString(s) + 2) / 3
}

// BoundContextPackJSON keeps high-priority fields while shrinking a machine
// readable pack to an approximate token budget. It reports any unavoidable
// minimum-envelope overflow in Warnings.
func BoundContextPackJSON(p model.ContextPack, maxTokens int) model.ContextPack {
	if maxTokens <= 0 {
		maxTokens = budgetFor(p.DetailLevel).maxTokens
	}
	p.MaxTokens = maxTokens
	trimmed := false
	marshal := func() []byte { data, _ := json.Marshal(p); return data }
	tooLarge := func() bool { return EstimateTokens(string(marshal())) > maxTokens }
	for tooLarge() {
		trimmed = true
		switch {
		case len(p.RecentActions) > 0:
			p.RecentActions = p.RecentActions[:len(p.RecentActions)-1]
		case len(p.SourceRefs) > 0:
			p.SourceRefs = p.SourceRefs[:len(p.SourceRefs)-1]
		case len(p.TestResults) > 0:
			p.TestResults = p.TestResults[:len(p.TestResults)-1]
		case len(p.GlobalMemory) > 0:
			p.GlobalMemory = p.GlobalMemory[:len(p.GlobalMemory)-1]
		case len(p.ConfirmedDecisions) > 1:
			p.ConfirmedDecisions = p.ConfirmedDecisions[:len(p.ConfirmedDecisions)-1]
		case len(p.ActualState) > 120:
			p.ActualState = truncateRunes(p.ActualState, len([]rune(p.ActualState))*3/4)
		case len(p.Goal) > 120:
			p.Goal = truncateRunes(p.Goal, len([]rune(p.Goal))*3/4)
		case len(p.LatestUserRequest) > 120:
			p.LatestUserRequest = truncateRunes(p.LatestUserRequest, len([]rune(p.LatestUserRequest))*3/4)
		case len(p.OpenTasks) > 1:
			p.OpenTasks = p.OpenTasks[:len(p.OpenTasks)-1]
		case len(p.ConfirmedDecisions) > 0:
			p.ConfirmedDecisions = p.ConfirmedDecisions[:len(p.ConfirmedDecisions)-1]
		case len(p.Constraints) > 1:
			p.Constraints = p.Constraints[:len(p.Constraints)-1]
		case len(p.ErrorsAndFailures) > 1:
			p.ErrorsAndFailures = p.ErrorsAndFailures[:len(p.ErrorsAndFailures)-1]
		default:
			p.Warnings = append(p.Warnings, "JSON envelope exceeds the requested token budget even after low-priority context was trimmed")
			p.EstimatedTokens = EstimateTokens(string(marshal()))
			p.BudgetTruncated = true
			return p
		}
	}
	if trimmed {
		p.BudgetTruncated = true
		p.Warnings = append(p.Warnings, "JSON context shortened to requested approximate token budget")
	}
	p.EstimatedTokens = EstimateTokens(string(marshal()))
	return p
}

func truncateRunes(value string, limit int) string {
	if limit < 0 {
		limit = 0
	}
	r := []rune(value)
	if len(r) <= limit {
		return value
	}
	return string(r[:limit]) + "…"
}
