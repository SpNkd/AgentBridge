package tui

import "github.com/charmbracelet/lipgloss"

type themeStyles struct {
	Name       string
	Header     lipgloss.Style
	TabActive  lipgloss.Style
	TabIdle    lipgloss.Style
	Panel      lipgloss.Style
	Title      lipgloss.Style
	Muted      lipgloss.Style
	Highlight  lipgloss.Style
	StatusBar  lipgloss.Style
	ErrorText  lipgloss.Style
	SuccessTxt lipgloss.Style
}

func makeTheme(dark bool) themeStyles {
	if !dark {
		return themeStyles{
			Name:       "light",
			Header:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("235")).Background(lipgloss.Color("254")).Padding(0, 1),
			TabActive:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255")).Background(lipgloss.Color("27")).Padding(0, 1),
			TabIdle:    lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Padding(0, 1),
			Panel:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("245")).Padding(1, 2),
			Title:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("25")),
			Muted:      lipgloss.NewStyle().Foreground(lipgloss.Color("243")),
			Highlight:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("27")),
			StatusBar:  lipgloss.NewStyle().Foreground(lipgloss.Color("236")).Background(lipgloss.Color("253")).Padding(0, 1),
			ErrorText:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("160")),
			SuccessTxt: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("28")),
		}
	}
	return themeStyles{
		Name:       "dark",
		Header:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("236")).Padding(0, 1),
		TabActive:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("62")).Padding(0, 1),
		TabIdle:    lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Padding(0, 1),
		Panel:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("62")).Padding(1, 2),
		Title:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("111")),
		Muted:      lipgloss.NewStyle().Foreground(lipgloss.Color("244")),
		Highlight:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("86")),
		StatusBar:  lipgloss.NewStyle().Foreground(lipgloss.Color("250")).Background(lipgloss.Color("235")).Padding(0, 1),
		ErrorText:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("203")),
		SuccessTxt: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("78")),
	}
}
