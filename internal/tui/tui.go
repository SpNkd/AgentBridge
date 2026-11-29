package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"
	"github.com/sergpolozov/agentbridge/internal/adapters"
	"github.com/sergpolozov/agentbridge/internal/config"
	ctxengine "github.com/sergpolozov/agentbridge/internal/context"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/storage"
	"github.com/sergpolozov/agentbridge/internal/syncer"
)

type tabID int

const (
	tabDashboard tabID = iota
	tabProjects
	tabSessions
	tabMemory
	tabTimeline
	tabSearch
	tabHandoff
	tabIntegrations
	tabDiagnostics
)

var tabNames = []string{
	"1:Dashboard", "2:Projects", "3:Sessions", "4:Memory",
	"5:Timeline", "6:Search", "7:Handoff", "8:Integrations", "9:Diagnostics",
}

// Model is the Bubble Tea state for the AgentBridge TUI.
type Model struct {
	cfg      config.Config
	store    *storage.Store
	db       *index.DB
	project  model.Project
	projects []model.Project
	sessions []model.SessionMeta
	memories []model.MemoryEntry
	events   []model.Event
	hits     []model.SearchHit
	handoff  string

	activeTab tabID
	darkTheme bool
	styles    themeStyles
	width     int
	height    int
	cursor    int
	statusMsg string
	searchIn  textinput.Model
	searching bool
	viewport  viewport.Model
}

// Run launches the interactive TUI.
func Run(cfg config.Config, store *storage.Store, db *index.DB, project model.Project) error {
	ti := textinput.New()
	ti.Placeholder = "Search memory, events, decisions..."
	ti.CharLimit = 128

	vp := viewport.New(80, 20)
	dark := !strings.EqualFold(cfg.Theme, "light")
	m := Model{
		cfg:       cfg,
		store:     store,
		db:        db,
		project:   project,
		activeTab: tabDashboard,
		darkTheme: dark,
		styles:    makeTheme(dark),
		searchIn:  ti,
		viewport:  vp,
		statusMsg: "Ready. Press 1-9 for tabs, / to search, r to sync, t for theme, q to quit.",
	}
	m.reloadData()
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err := p.Run()
	return err
}

func (m *Model) reloadData() {
	m.projects, _ = m.store.ListProjects()
	if m.project.ID != "" {
		m.sessions, _ = m.store.ListSessions(m.project.ID)
		m.memories, _ = m.store.ListMemories(m.project.ID)
		m.events, _ = m.store.ReadEvents(m.project.ID, 50)
		pack, err := ctxengine.BuildContextPack(m.cfg, m.store, m.db, m.project, model.DetailStandard, false, false)
		if err == nil {
			m.handoff = ctxengine.FormatMarkdown(pack)
		}
	}
	m.refreshViewport()
}

func (m *Model) refreshViewport() {
	content := m.renderTabContent()
	m.viewport.SetContent(content)
}

func (m Model) Init() tea.Cmd {
	return nil
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		vpH := msg.Height - 7
		if vpH < 5 {
			vpH = 5
		}
		vpW := msg.Width - 6
		if vpW < 20 {
			vpW = 20
		}
		m.viewport.Width = vpW
		m.viewport.Height = vpH
		m.refreshViewport()
		return m, nil

	case tea.KeyMsg:
		if m.searching {
			switch msg.String() {
			case "esc":
				m.searching = false
				m.searchIn.Blur()
				return m, nil
			case "enter":
				m.searching = false
				m.searchIn.Blur()
				q := strings.TrimSpace(m.searchIn.Value())
				if q != "" && m.db != nil && m.project.ID != "" {
					hits, err := m.db.Search(m.project.ID, q, "", 30)
					if err != nil {
						m.statusMsg = "Search error: " + err.Error()
					} else {
						m.hits = hits
						m.statusMsg = fmt.Sprintf("Found %d matches for %q", len(hits), q)
					}
				}
				m.refreshViewport()
				return m, nil
			}
			m.searchIn, cmd = m.searchIn.Update(msg)
			return m, cmd
		}

		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "1", "2", "3", "4", "5", "6", "7", "8", "9":
			idx := int(msg.String()[0] - '1')
			if idx >= 0 && idx < len(tabNames) {
				m.activeTab = tabID(idx)
				m.cursor = 0
				m.viewport.GotoTop()
				m.refreshViewport()
			}
		case "tab", "right":
			m.activeTab = tabID((int(m.activeTab) + 1) % len(tabNames))
			m.cursor = 0
			m.viewport.GotoTop()
			m.refreshViewport()
		case "shift+tab", "left":
			m.activeTab = tabID((int(m.activeTab) - 1 + len(tabNames)) % len(tabNames))
			m.cursor = 0
			m.viewport.GotoTop()
			m.refreshViewport()
		case "/":
			m.activeTab = tabSearch
			m.searching = true
			m.searchIn.Focus()
			m.refreshViewport()
			return m, textinput.Blink
		case "t":
			m.darkTheme = !m.darkTheme
			m.styles = makeTheme(m.darkTheme)
			m.statusMsg = "Theme switched to " + m.styles.Name
			m.refreshViewport()
		case "r":
			if m.project.ID != "" {
				stats, err := syncer.SyncProject(m.cfg, m.store, m.db, m.project)
				if err != nil {
					m.statusMsg = "Sync error: " + err.Error()
				} else {
					_ = syncer.UpdateStateSummary(m.store, m.project, stats)
					m.statusMsg = fmt.Sprintf("Synced: %d sessions matched, %d new events", stats.SessionsMatched, stats.EventsImported)
				}
				m.reloadData()
			}
		case "down", "j":
			m.cursor++
			m.viewport.ScrollDown(1)
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
			m.viewport.ScrollUp(1)
		}
	}
	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

func (m Model) View() string {
	header := m.styles.Header.Render(fmt.Sprintf(" AgentBridge  |  Project: %s (%s) ", m.project.Name, m.project.ID))

	var tabs []string
	for i, name := range tabNames {
		if tabID(i) == m.activeTab {
			tabs = append(tabs, m.styles.TabActive.Render(name))
		} else {
			tabs = append(tabs, m.styles.TabIdle.Render(name))
		}
	}
	tabBar := lipgloss.JoinHorizontal(lipgloss.Top, tabs...)

	body := m.styles.Panel.Render(m.viewport.View())
	status := m.styles.StatusBar.Render(m.statusMsg)
	return lipgloss.JoinVertical(lipgloss.Left, header, tabBar, body, status)
}

func (m Model) renderTabContent() string {
	switch m.activeTab {
	case tabDashboard:
		return m.renderDashboard()
	case tabProjects:
		return m.renderProjects()
	case tabSessions:
		return m.renderSessions()
	case tabMemory:
		return m.renderMemory()
	case tabTimeline:
		return m.renderTimeline()
	case tabSearch:
		return m.renderSearch()
	case tabHandoff:
		return m.renderHandoff()
	case tabIntegrations:
		return m.renderIntegrations()
	case tabDiagnostics:
		return m.renderDiagnostics()
	default:
		return ""
	}
}

func (m Model) renderDashboard() string {
	var b strings.Builder
	b.WriteString(m.styles.Title.Render("Project Dashboard") + "\n\n")
	fmt.Fprintf(&b, "Name:      %s\n", m.project.Name)
	fmt.Fprintf(&b, "ID:        %s\n", m.project.ID)
	fmt.Fprintf(&b, "Path:      %s\n", m.project.CanonicalPath)
	fmt.Fprintf(&b, "Sessions:  %d\n", len(m.sessions))
	fmt.Fprintf(&b, "Memories:  %d\n", len(m.memories))
	fmt.Fprintf(&b, "Events:    %d (recent buffer)\n\n", len(m.events))

	if goal, err := m.store.ReadProjectFile(m.project.ID, "GOAL.md"); err == nil {
		b.WriteString(m.styles.Highlight.Render("GOAL.md") + "\n" + strings.TrimSpace(goal) + "\n\n")
	}
	if tasks, err := m.store.ListTasks(m.project.ID); err == nil && len(tasks) > 0 {
		b.WriteString(m.styles.Highlight.Render("Open Tasks") + "\n")
		for _, t := range tasks {
			if t.Status != "done" {
				fmt.Fprintf(&b, "  - [%s] %s (%s)\n", t.ID, t.Title, t.Status)
			}
		}
	}
	return b.String()
}

func (m Model) renderProjects() string {
	var b strings.Builder
	b.WriteString(m.styles.Title.Render(fmt.Sprintf("Registered Projects (%d)", len(m.projects))) + "\n\n")
	for _, p := range m.projects {
		mark := " "
		if p.ID == m.project.ID {
			mark = "*"
		}
		fmt.Fprintf(&b, "%s %-28s  %s\n", mark, p.ID, p.CanonicalPath)
	}
	return b.String()
}

func (m Model) renderSessions() string {
	var b strings.Builder
	b.WriteString(m.styles.Title.Render(fmt.Sprintf("Imported Sessions (%d)", len(m.sessions))) + "\n\n")
	for _, s := range m.sessions {
		fmt.Fprintf(&b, "[%s] %s  (%s, %d events)\n  Latest: %s\n\n",
			s.Agent, s.ID, s.UpdatedAt.Format(time.RFC3339), s.EventCount, s.LatestPrompt)
	}
	return b.String()
}

func (m Model) renderMemory() string {
	var b strings.Builder
	b.WriteString(m.styles.Title.Render(fmt.Sprintf("Long-Term Memory (%d)", len(m.memories))) + "\n\n")
	for _, mem := range m.memories {
		fmt.Fprintf(&b, "### %s [%s | %s | %s]\n%s\n\n",
			mem.Title, mem.Category, mem.Provenance.Agent, mem.Provenance.Confidence, mem.Content)
	}
	return b.String()
}

func (m Model) renderTimeline() string {
	var b strings.Builder
	b.WriteString(m.styles.Title.Render(fmt.Sprintf("Recent Timeline (%d events)", len(m.events))) + "\n\n")
	for i := len(m.events) - 1; i >= 0; i-- {
		ev := m.events[i]
		fmt.Fprintf(&b, "%s [%s/%s] %s: %s\n",
			ev.Timestamp.Format("15:04:05"), ev.Agent, ev.Type, ev.Title, strings.ReplaceAll(ev.Content, "\n", " "))
	}
	return b.String()
}

func (m Model) renderSearch() string {
	var b strings.Builder
	b.WriteString(m.styles.Title.Render("FTS5 Search") + "\n\n")
	b.WriteString(m.searchIn.View() + "\n\n")
	if len(m.hits) == 0 {
		b.WriteString(m.styles.Muted.Render("Press '/' to type a query and Enter to search."))
	} else {
		for _, h := range m.hits {
			fmt.Fprintf(&b, "[%s | %s] %s\n  %s\n  Source: %s\n\n", h.Kind, h.Agent, h.Title, h.Snippet, h.SourcePath)
		}
	}
	return b.String()
}

func (m Model) renderHandoff() string {
	style := "dark"
	if !m.darkTheme {
		style = "light"
	}
	r, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(style),
		glamour.WithWordWrap(max(40, m.viewport.Width-4)),
	)
	if err != nil {
		return m.handoff
	}
	rendered, err := r.Render(m.handoff)
	if err != nil {
		return m.handoff
	}
	return rendered
}

func (m Model) renderIntegrations() string {
	return m.styles.Title.Render("Agent Integrations (MCP stdio + Fallback)") + "\n\n" +
		"Claude Code:\n  claude mcp add agentbridge -- agentbridge mcp --project " + m.project.CanonicalPath + "\n\n" +
		"Codex CLI/Desktop (~/.codex/config.toml):\n  [mcp_servers.agentbridge]\n  command = \"agentbridge\"\n  args = [\"mcp\", \"--project\", \"" + m.project.CanonicalPath + "\"]\n\n" +
		"Gemini CLI / Antigravity (mcp_config.json):\n  {\"mcpServers\": {\"agentbridge\": {\"command\": \"agentbridge\", \"args\": [\"mcp\", \"--project\", \"" + m.project.CanonicalPath + "\"]}}}\n\n" +
		"CLI Fallback (if MCP unavailable):\n  agentbridge context --level standard\n"
}

func (m Model) renderDiagnostics() string {
	var b strings.Builder
	b.WriteString(m.styles.Title.Render("Diagnostics & Scan Targets") + "\n\n")
	fmt.Fprintf(&b, "AgentBridge Home: %s\n", m.store.Home)
	fmt.Fprintf(&b, "Redact Secrets:   %v\n\n", m.store.RedactSecrets)
	for _, ad := range adapters.Registry(m.cfg) {
		fmt.Fprintf(&b, "Provider: %s\n", ad.DisplayName())
		for _, t := range ad.ScanTargets() {
			status := "missing"
			if t.Exists {
				status = "found"
			}
			fmt.Fprintf(&b, "  - [%s] %s (env: %s)\n", status, t.Path, t.EnvVar)
		}
	}
	return b.String()
}
