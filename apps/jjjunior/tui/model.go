package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

type (
	connectedMsg    struct{}
	disconnectedMsg struct{ err error }
	statusMsg       struct {
		status protocol.Status
		err    error
	}
	statusTickMsg struct{}
	abortedMsg    struct{ err error }
	refreshedMsg  struct{ err error }
)

// maxLines bounds the memory of a long-running step.
const maxLines = 5000

type step struct {
	id, issue, title, status string
	lines                    []string
	tokens                   int
	cost                     float64
	started, ended           time.Time
}

func (s *step) append(lines ...string) {
	s.lines = append(s.lines, lines...)
	if over := len(s.lines) - maxLines; over > 0 {
		s.lines = slices.Delete(s.lines, 0, over)
	}
}

type keyMap struct {
	up, down, focus, scroll, ends, follow, abort, refresh, config, quit key.Binding
}

var keys = keyMap{
	up:      key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
	down:    key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
	focus:   key.NewBinding(key.WithKeys("tab", "enter", "left", "right", "h", "l"), key.WithHelp("tab", "switch pane")),
	scroll:  key.NewBinding(key.WithKeys("pgup", "pgdown", "ctrl+u", "ctrl+d"), key.WithHelp("pgup/pgdn", "scroll")),
	ends:    key.NewBinding(key.WithKeys("g", "G", "home", "end"), key.WithHelp("g/G", "top/bottom")),
	follow:  key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "follow")),
	abort:   key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "abort")),
	refresh: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "check now")),
	config:  key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "config")),
	quit:    key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
}

type model struct {
	client   *client
	steps    []*step // steps[0] is the server itself; the rest are grouped by issue
	byID     map[string]*step
	selected int

	follow       bool // select steps as they start
	outputFocus  bool
	confirmAbort string // issue that a second press aborts
	connected    bool
	status       protocol.Status
	notice       string
	form         *form // the config screen, when open

	width, height int
	view          viewport.Model
	spin          spinner.Model
	help          help.Model

	now func() time.Time
}

func newModel(c *client) *model {
	view := viewport.New()
	view.SoftWrap = true
	m := &model{
		client: c,
		follow: true,
		view:   view,
		spin:   spinner.New(spinner.WithSpinner(spinner.MiniDot)),
		help:   help.New(),
		now:    time.Now,
	}
	m.help.Styles.ShortKey = dimStyle
	m.help.Styles.ShortDesc = dimStyle
	m.help.Styles.ShortSeparator = dimStyle
	m.help.Styles.Ellipsis = dimStyle
	m.reset()
	return m
}

// reset forgets the steps; the server sends them again on connecting.
func (m *model) reset() {
	server := &step{title: "server"}
	m.steps, m.byID, m.selected = []*step{server}, map[string]*step{"": server}, 0
	m.refresh(true)
}

func (m *model) Init() tea.Cmd { return tea.Batch(m.spin.Tick, m.loadStatus) }

func (m *model) loadStatus() tea.Msg {
	status, err := m.client.status()
	return statusMsg{status, err}
}

func (m *model) current() *step { return m.steps[m.selected] }

func (m *model) running() (n int) {
	for _, s := range m.steps {
		if s.status == protocol.Running {
			n++
		}
	}
	return n
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case protocol.Event:
		m.apply(msg)
	case connectedMsg:
		m.connected = true
		m.reset()
	case disconnectedMsg:
		m.connected = false
	case refreshedMsg:
		if msg.err != nil {
			m.notice = "check: " + msg.err.Error()
		}
	case statusMsg:
		if msg.err == nil {
			m.status = msg.status
		}
		return m, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return statusTickMsg{} })
	case statusTickMsg:
		return m, m.loadStatus
	case abortedMsg:
		if msg.err != nil {
			m.notice = "abort: " + msg.err.Error()
		}
	case tea.KeyPressMsg:
		if m.form != nil {
			return m, m.form.update(m, msg)
		}
		return m, m.press(msg)
	case tea.MouseClickMsg:
		if m.form == nil {
			m.click(msg.Mouse())
		}
	case tea.MouseWheelMsg:
		var cmd tea.Cmd
		m.view, cmd = m.view.Update(msg)
		return m, cmd
	default:
		// The form's own messages, and its inputs' private ones such as a
		// clipboard paste.
		if m.form != nil {
			return m, m.form.update(m, msg)
		}
	}
	return m, nil
}

func (m *model) apply(e protocol.Event) {
	if e.Type == protocol.Output {
		s, ok := m.byID[e.Step]
		if !ok {
			s = m.steps[0]
		}
		lines := format(e.Kind, e.Text)
		if len(s.lines) == 0 && lines[0] != "" {
			s.append("") // every pane starts a line below its title
		}
		s.append(lines...)
		if s == m.current() {
			m.refresh(m.view.AtBottom())
		}
		return
	}

	s, ok := m.byID[e.ID]
	if !ok {
		s = &step{id: e.ID, issue: e.Issue, title: e.Title, started: m.at(e.Started)}
		m.byID[e.ID] = s
		m.insert(s)
	}
	s.status, s.tokens, s.cost = e.Status, e.Tokens, e.Cost
	if e.Status != protocol.Running {
		s.ended = m.at(e.Ended)
	} else if !ok && m.follow { // a running step is sent again as it uses tokens
		m.selectStep(slices.Index(m.steps, s))
	}
}

// at is the server's time for something, or now if it sent none.
func (m *model) at(milliseconds int64) time.Time {
	if milliseconds == 0 {
		return m.now()
	}
	return time.UnixMilli(milliseconds)
}

// insert keeps the steps of one issue together and the selection on the same step.
func (m *model) insert(s *step) {
	current := m.current()
	at := len(m.steps)
	for i, other := range m.steps {
		if other.issue == s.issue {
			at = i + 1
		}
	}
	m.steps = slices.Insert(m.steps, at, s)
	m.selected = slices.Index(m.steps, current)
}

func (m *model) press(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, keys.quit) {
		return tea.Quit
	}
	confirmed := m.confirmAbort
	m.confirmAbort, m.notice = "", ""

	switch {
	case key.Matches(msg, keys.config):
		return m.openForm()
	case key.Matches(msg, keys.refresh):
		return func() tea.Msg { return refreshedMsg{m.client.refresh()} }
	case key.Matches(msg, keys.abort):
		issue := m.current().issue
		switch {
		case issue == "":
		case confirmed != issue:
			m.confirmAbort = issue
		default:
			return func() tea.Msg { return abortedMsg{m.client.abort(issue)} }
		}
	case key.Matches(msg, keys.focus):
		m.outputFocus = !m.outputFocus
	case key.Matches(msg, keys.follow):
		m.follow = true
		for i, s := range slices.Backward(m.steps) {
			if s.status == protocol.Running {
				m.selectStep(i)
				break
			}
		}
		m.view.GotoBottom()
	case key.Matches(msg, keys.ends):
		if s := msg.String(); s == "g" || s == "home" {
			m.view.GotoTop()
		} else {
			m.view.GotoBottom()
		}
	case !m.outputFocus && key.Matches(msg, keys.up):
		m.follow = false
		m.selectStep(m.selected - 1)
	case !m.outputFocus && key.Matches(msg, keys.down):
		m.follow = false
		m.selectStep(m.selected + 1)
	default:
		var cmd tea.Cmd
		m.view, cmd = m.view.Update(msg)
		return cmd
	}
	return nil
}

func (m *model) selectStep(i int) {
	i = max(0, min(i, len(m.steps)-1))
	if i != m.selected {
		m.selected = i
		m.refresh(true)
	}
}

func (m *model) refresh(toBottom bool) {
	m.view.SetContent(strings.Join(m.current().lines, "\n"))
	if toBottom {
		m.view.GotoBottom()
	}
}

// format makes untrusted process output safe for the layout and styles it by kind.
func format(kind, text string) []string {
	text = strings.ReplaceAll(ansi.Strip(text), "\t", "    ")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, line := range lines {
		line = clean(line)
		switch kind {
		case "tool": // what went in
			line = marked(i, toolStyle.Render("▸"), dimStyle.Render(line))
		case "result": // what came out stays in the terminal's own colour
			line = marked(i, toolStyle.Render("◂"), line)
		case "success":
			line = marked(i, okStyle.Render("✔"), line)
		case "error":
			line = marked(i, errorStyle.Render("✖"), line)
		case "aborted":
			line = marked(i, warnStyle.Bold(false).Render("⊘"), line)
		case "log":
			symbol := dimStyle.Render("•")
			switch { // the verdicts a run ends with, logged as "id: state"
			case strings.HasSuffix(line, ": approved"):
				symbol = okStyle.Render("✔")
			case strings.HasSuffix(line, ": needs-human"):
				symbol = warnStyle.Bold(false).Render("⚠")
			}
			line = marked(i, symbol, line)
		}
		lines[i] = line
	}
	if kind == "tool" || kind == "text" || kind == "success" {
		return append([]string{""}, lines...)
	}
	return lines
}

// marked puts the symbol before an entry and indents what else belongs to it.
func marked(i int, symbol, line string) string {
	if i > 0 {
		symbol = " "
	}
	return symbol + " " + line
}

// dollars formats a cost in US dollars.
func dollars(cost float64) string {
	if cost < 0.01 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", cost)
}

// count abbreviates a number of tokens.
func count(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 999_950: // above this, thousands would round to 1000.0k
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1e6)
}

func elapsed(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

// clean drops escape sequences and control characters.
func clean(line string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, ansi.Strip(line))
}
