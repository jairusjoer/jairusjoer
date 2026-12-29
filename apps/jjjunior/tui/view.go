package main

import (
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
	headerHeight = 1
	footerHeight = 1
	frame        = 2 // top and bottom, or left and right, border
	padding      = 2
)

func (m *model) listWidth() int { return max(24, min(m.width/3, 44)) }

func (m *model) paneHeight() int { return max(frame+2, m.height-headerHeight-footerHeight) }

func (m *model) layout() {
	atBottom := m.view.AtBottom() // somebody reading further up stays there
	m.view.SetWidth(max(1, m.width-m.listWidth()-frame-padding))
	m.view.SetHeight(max(1, m.paneHeight()-frame-1)) // one line for the pane title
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

// line puts the stats of a step at the right of its name.
func (m *model) line(left string, s *step, width int) string {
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
	return left + strings.Repeat(" ", max(0, space-lipgloss.Width(left))) + right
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
		rows = append(rows, m.line(marker+m.icon(s.status)+" "+title, s, width))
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
	row := mouse.Y - headerHeight - 1
	if row < 0 || row >= height {
		return
	}
	if row += m.window(index, height); row < len(index) && index[row] >= 0 {
		m.follow = false
		m.selectStep(index[row])
	}
}

func pane(focused bool, width, height int, content string) string {
	style := paneStyle.Width(width).Height(height)
	if focused {
		style = style.BorderForeground(lipgloss.Cyan)
	}
	return style.Render(content)
}

func (m *model) header() string {
	state := dimStyle.Render("• watching")
	switch {
	case !m.connected:
		state = errorStyle.Render("✖ waiting for the server…")
	case m.running() > 0:
		state = toolStyle.Render(m.spin.View() + " working")
	}
	header := " " + brandStyle.Render("JJJUNIOR") + "  " + state
	// Warnings can carry agent errors, so they are cleaned like output.
	warnings := strings.Join(m.status.Warnings, " · ")
	if m.notice != "" {
		warnings = m.notice
	}
	if warnings != "" {
		header += "  " + warnStyle.Render("⚠ "+clean(strings.ReplaceAll(warnings, "\n", " ")))
	}
	return ansi.Truncate(header, m.width, "…")
}

func (m *model) render() string {
	if m.width == 0 {
		return ""
	}
	listWidth, height := m.listWidth(), m.paneHeight()

	var body string
	var bindings []key.Binding
	if m.form != nil {
		body = pane(true, m.width, height, m.form.view(m.width-frame-padding))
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
		title = m.line(m.icon(s.status)+" "+title, s, m.view.Width())

		body = lipgloss.JoinHorizontal(lipgloss.Top,
			pane(!m.outputFocus, listWidth, height, list),
			pane(m.outputFocus, m.width-listWidth, height, title+"\n"+m.view.View()),
		)
		bindings = []key.Binding{keys.up, keys.down, keys.focus, keys.abort, keys.refresh, keys.config, keys.quit, keys.scroll, keys.follow, keys.ends}
	}

	m.help.SetWidth(m.width - 1)
	footer := " " + m.help.ShortHelpView(bindings)
	if m.confirmAbort != "" {
		footer = " " + warnStyle.Render("⚠ Press x again to abort the run of "+m.confirmAbort+".")
	}

	return strings.Join([]string{m.header(), body, ansi.Truncate(footer, m.width, "…")}, "\n")
}

func (m *model) View() tea.View {
	view := tea.NewView(m.render())
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	view.WindowTitle = "jjjunior"
	return view
}
