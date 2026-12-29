package main

import (
	"image/color"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

// The terminal's own palette, so light and dark themes both work.
var (
	bold       = lipgloss.NewStyle().Bold(true)
	dimStyle   = lipgloss.NewStyle().Faint(true)
	toolStyle  = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Green)
	errorStyle = lipgloss.NewStyle().Foreground(lipgloss.Red)
	brandStyle = bold.Foreground(lipgloss.Green)
	warnStyle  = bold.Foreground(lipgloss.Yellow)
	paneStyle  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).BorderForeground(lipgloss.BrightBlack)
)

const (
	footerHeight = 1
	frame        = 2 // top and bottom, or left and right, border
	padding      = 2
)

func (m *model) listWidth() int { return max(24, min(m.width/3, 44)) }

func (m *model) paneHeight() int { return max(frame+2, m.height-footerHeight) }

func (m *model) layout() {
	atBottom := m.view.AtBottom() // somebody reading further up stays there
	m.view.SetWidth(max(1, m.width-m.listWidth()-frame-padding))
	m.view.SetHeight(max(1, m.paneHeight()-frame))
	m.refresh(atBottom)
}

// look is the symbol and colour of a status.
func (m *model) look(status string) (string, lipgloss.Style) {
	switch status {
	case protocol.Running:
		return m.spin.View(), toolStyle
	case protocol.Done:
		return "✔", okStyle
	case protocol.Failed:
		return "✖", errorStyle
	case protocol.Aborted:
		return "⊘", warnStyle.Bold(false)
	}
	return "•", dimStyle
}

func (m *model) icon(status string) string {
	symbol, style := m.look(status)
	return style.Render(symbol)
}

// name is the colour of a step's name.
func (m *model) name(s *step) lipgloss.Style {
	if s.status == "" {
		return lipgloss.NewStyle() // the server is not a step with a state
	}
	_, style := m.look(s.status)
	return style
}

func (m *model) duration(s *step) string {
	switch {
	case s.started.IsZero():
		return ""
	case s.ended.IsZero():
		return elapsed(m.now().Sub(s.started))
	}
	return elapsed(s.ended.Sub(s.started))
}

// line puts the stats of a step at the right of its name, joined by fill.
func (m *model) line(left string, s *step, width int, fill func(int) string) string {
	var stats []string
	if s.cost > 0 {
		stats = append(stats, dollars(s.cost))
	}
	if s.tokens > 0 {
		stats = append(stats, count(s.tokens))
	}
	stats = append(stats, m.duration(s))
	// In a narrow pane the name matters more: cost goes first, then tokens.
	for len(stats) > 1 && lipgloss.Width(left)+1+lipgloss.Width(strings.Join(stats, "  ")) > width {
		stats = stats[1:]
	}
	right := dimStyle.Render(strings.Join(stats, "  "))
	space := width - lipgloss.Width(right)
	left = ansi.Truncate(left, max(0, space-1), "…")
	return left + fill(max(0, space-lipgloss.Width(left))) + right
}

// rows renders the step list; index maps each row to its step, or -1 for an issue header.
func (m *model) rows(width int) (rows []string, index []int) {
	issue := ""
	for i, s := range m.steps {
		if s.issue != issue {
			issue = s.issue
			rows = append(rows, "", bold.Render(ansi.TruncateLeft(issue, max(0, ansi.StringWidth(issue)-width+1), "…")))
			index = append(index, -1, -1)
		}
		marker := "  "
		style := m.name(s)
		if i == m.selected {
			marker, style = toolStyle.Render("▌ "), style.Bold(true)
		}
		title := style.Render(s.title)
		rows = append(rows, m.line(marker+m.icon(s.status)+" "+title, s, width, blank))
		index = append(index, i)
	}
	return rows, index
}

// window returns the first visible list row, keeping the selection on screen.
func (m *model) window(index []int, height int) int {
	for row, i := range index {
		if i == m.selected {
			return max(0, min(row-height/2, len(index)-height))
		}
	}
	return 0
}

func (m *model) click(mouse tea.Mouse) {
	if mouse.Button != tea.MouseLeft {
		return
	}
	if mouse.X >= m.listWidth() {
		m.outputFocus = true
		return
	}
	m.outputFocus = false
	height := m.paneHeight() - frame
	_, index := m.rows(m.listWidth() - frame - padding)
	row := mouse.Y - 1
	if row < 0 || row >= height {
		return
	}
	if row += m.window(index, height); row < len(index) && index[row] >= 0 {
		m.follow = false
		m.selectStep(index[row])
	}
}

func blank(n int) string { return strings.Repeat(" ", n) }

func paneColor(focused bool) color.Color {
	if focused {
		return lipgloss.Cyan
	}
	return lipgloss.BrightBlack
}

// pane is a box with its title in the upper border. The title may be width-4
// cells wide.
func pane(focused bool, width, height int, title, content string) string {
	color := paneColor(focused)
	box := paneStyle.Width(width).Height(height).BorderForeground(color).Render(content)
	_, rest, _ := strings.Cut(box, "\n")
	border := lipgloss.NewStyle().Foreground(color)
	title = ansi.Truncate(title, max(0, width-4), "…")
	line := strings.Repeat("─", max(0, width-4-lipgloss.Width(title)))
	return border.Render("╭ ") + title + border.Render(" "+line+"╮") + "\n" + rest
}

// brand is the title of the leftmost pane: the name and what the server does.
func (m *model) brand() string {
	state := dimStyle.Render("• watching")
	switch {
	case !m.connected:
		state = errorStyle.Render("✖ no server")
	case m.running() > 0:
		state = toolStyle.Render(m.spin.View() + " working")
	}
	return brandStyle.Render("JJJUNIOR") + "  " + state
}

func (m *model) warnings() string {
	// Warnings can carry agent errors, so they are cleaned like output.
	warnings := strings.Join(m.status.Warnings, " · ")
	if m.notice != "" {
		warnings = m.notice
	}
	if warnings == "" {
		return ""
	}
	return warnStyle.Render("⚠ "+clean(strings.ReplaceAll(warnings, "\n", " "))) + "  "
}

func (m *model) render() string {
	if m.width == 0 {
		return ""
	}
	listWidth, height := m.listWidth(), m.paneHeight()

	var body string
	var bindings []key.Binding
	if m.form != nil {
		body = pane(true, m.width, height, m.brand(), m.form.view(m.width-frame-padding))
		bindings = []key.Binding{formKeys.up, formKeys.down, formKeys.save, formKeys.back}
	} else {
		rows, index := m.rows(listWidth - frame - padding)
		first := m.window(index, height-frame)
		list := strings.Join(rows[first:min(len(rows), first+height-frame)], "\n")

		s := m.current()
		title := m.name(s).Bold(true).Render(s.title)
		if s.issue != "" {
			title += bold.Render(" · " + s.issue)
		}
		width := m.width - listWidth
		if s.status == "" { // the server has no stats
			title = m.icon(s.status) + " " + title
		} else {
			// The stats sit in the border too, so the line runs up to them.
			rule := lipgloss.NewStyle().Foreground(paneColor(m.outputFocus))
			title = m.line(m.icon(s.status)+" "+title, s, width-5, func(n int) string {
				if n < 2 {
					return blank(n)
				}
				return " " + rule.Render(strings.Repeat("─", n-2)) + " "
			})
		}

		body = lipgloss.JoinHorizontal(lipgloss.Top,
			pane(!m.outputFocus, listWidth, height, m.brand(), list),
			pane(m.outputFocus, width, height, title, m.view.View()),
		)
		bindings = []key.Binding{keys.up, keys.down, keys.focus, keys.abort, keys.refresh, keys.config, keys.quit, keys.scroll, keys.follow, keys.ends}
	}

	warnings := m.warnings()
	m.help.SetWidth(max(1, m.width-1-lipgloss.Width(warnings)))
	footer := " " + warnings + m.help.ShortHelpView(bindings)
	if m.confirmAbort != "" {
		footer = " " + warnStyle.Render("⚠ Press x again to abort the run of "+m.confirmAbort+".")
	}

	return body + "\n" + ansi.Truncate(footer, m.width, "…")
}

func (m *model) View() tea.View {
	view := tea.NewView(m.render())
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	view.WindowTitle = "jjjunior"
	return view
}
