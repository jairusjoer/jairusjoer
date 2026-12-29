package main

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

type (
	configMsg struct {
		config protocol.Config
		err    error
	}
	savedMsg struct{ err error }
)

// field is one setting: how to show it and how to read it back.
type field struct {
	name, hint string
	get        func(protocol.Config) string
	set        func(*protocol.Config, string) error
}

func text(name, hint string, of func(*protocol.Config) *string) field {
	return field{name, hint,
		func(c protocol.Config) string { return *of(&c) },
		func(c *protocol.Config, v string) error { *of(c) = strings.TrimSpace(v); return nil }}
}

func number(name, hint string, of func(*protocol.Config) *int) field {
	return field{name, hint,
		func(c protocol.Config) string { return strconv.Itoa(*of(&c)) },
		func(c *protocol.Config, v string) error {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return fmt.Errorf("%s must be a number", name)
			}
			*of(c) = n
			return nil
		}}
}

var fields = []field{
	text("scope", "group, owner or repository path", func(c *protocol.Config) *string { return &c.Scope }),
	text("harness", "claude or opencode", func(c *protocol.Config) *string { return &c.Harness }),
	text("assignee", "empty: the signed-in user", func(c *protocol.Config) *string { return &c.Assignee }),
	text("triggerLabel", "label that opts an issue in", func(c *protocol.Config) *string { return &c.TriggerLabel }),
	number("maxRounds", "CI fixes per round, and review rounds", func(c *protocol.Config) *int { return &c.MaxRounds }),
	number("parallel", "runs at once", func(c *protocol.Config) *int { return &c.Parallel }),
	text("timeout", "per agent call and CI wait, e.g. 60m", func(c *protocol.Config) *string { return &c.Timeout }),
}

// form is the config screen.
type form struct {
	inputs  []textinput.Model
	focused int
	loaded  bool
	message string
}

func (m *model) openForm() tea.Cmd {
	f := &form{message: "loading…"}
	for range fields {
		input := textinput.New()
		input.Prompt = ""
		f.inputs = append(f.inputs, input)
	}
	m.form = f
	return tea.Batch(f.inputs[0].Focus(), func() tea.Msg {
		config, err := m.client.config()
		return configMsg{config, err}
	})
}

var formKeys = struct{ up, down, save, back key.Binding }{
	up:   key.NewBinding(key.WithKeys("up", "shift+tab"), key.WithHelp("↑", "previous")),
	down: key.NewBinding(key.WithKeys("down", "tab"), key.WithHelp("↓", "next")),
	save: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "save")),
	back: key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
}

func (f *form) update(m *model, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case configMsg:
		if msg.err != nil {
			f.message = msg.err.Error()
			return nil
		}
		for i, field := range fields {
			f.inputs[i].SetValue(field.get(msg.config))
		}
		f.loaded, f.message = true, ""
		return nil
	case savedMsg:
		f.message = "saved"
		if msg.err != nil {
			f.message = msg.err.Error()
		}
		return nil
	case tea.KeyPressMsg:
		switch {
		case msg.String() == "ctrl+c":
			return tea.Quit
		case key.Matches(msg, formKeys.back):
			m.form = nil
			return nil
		case key.Matches(msg, formKeys.up):
			return f.focus(f.focused - 1)
		case key.Matches(msg, formKeys.down):
			return f.focus(f.focused + 1)
		case key.Matches(msg, formKeys.save):
			return f.save(m)
		}
	}
	var cmd tea.Cmd
	f.inputs[f.focused], cmd = f.inputs[f.focused].Update(msg)
	return cmd
}

func (f *form) focus(i int) tea.Cmd {
	f.inputs[f.focused].Blur()
	f.focused = (i + len(f.inputs)) % len(f.inputs)
	return f.inputs[f.focused].Focus()
}

func (f *form) save(m *model) tea.Cmd {
	if !f.loaded {
		return nil // saving now would blank every setting
	}
	var config protocol.Config
	for i, field := range fields {
		if err := field.set(&config, f.inputs[i].Value()); err != nil {
			f.message = err.Error()
			return nil
		}
	}
	f.message = "saving…"
	return func() tea.Msg { return savedMsg{m.client.save(config)} }
}

func (f *form) view(width int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", bold.Render("Configuration"))
	for i := range f.inputs {
		marker := "  "
		if i == f.focused {
			marker = toolStyle.Render("▌ ")
		}
		f.inputs[i].SetWidth(max(10, width-18))
		fmt.Fprintf(&b, "%s%-14s %s\n", marker, fields[i].name, f.inputs[i].View())
	}
	fmt.Fprintf(&b, "\n%s", dimStyle.Render(fields[f.focused].hint))
	if f.message != "" {
		fmt.Fprintf(&b, "\n\n%s", message(clean(f.message)))
	}
	return b.String()
}

// message marks the form's state; anything it does not know is an error.
func message(text string) string {
	switch text {
	case "loading…", "saving…":
		return dimStyle.Render("• " + text)
	case "saved":
		return okStyle.Render("✔ " + text)
	}
	return errorStyle.Render("✖ " + text)
}
