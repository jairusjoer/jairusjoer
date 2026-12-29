package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/internal/testenv"
)

// fakeServer answers like the server does, over a real socket.
type fakeServer struct {
	mu        sync.Mutex
	saved     protocol.Config
	aborted   string
	refreshed bool
}

func serve(t *testing.T) (*fakeServer, *client) {
	dir := testenv.ShortDir(t)
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.Status{Warnings: []string{"claude not found"}})
	})
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.Config{Harness: "claude", MaxRounds: 3, Parallel: 2, Timeout: "60m"})
	})
	mux.HandleFunc("PUT /config", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewDecoder(r.Body).Decode(&f.saved)
		if f.saved.Scope == "bad" {
			http.Error(w, "scope is wrong", http.StatusBadRequest)
		}
	})
	mux.HandleFunc("POST /issues/{id}/abort", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.aborted = r.PathValue("id")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /refresh", func(http.ResponseWriter, *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.refreshed = true
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "event: step\ndata: {\"type\":\"step\",\"id\":\"1\",\"issue\":\"g/p#1\",\"title\":\"review\",\"status\":\"running\"}\n\n")
	})
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return f, newClient(listener.Addr().String())
}

// drive feeds a message to the model and then whatever its commands return,
// apart from timers.
func drive(m *model, msg tea.Msg) {
	_, cmd := m.Update(msg)
	collect(m, cmd)
}

func collect(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	select {
	case msg := <-result:
		switch msg := msg.(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				collect(m, c)
			}
		case configMsg, savedMsg, abortedMsg, refreshedMsg:
			drive(m, msg)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

func press(m *model, keys ...string) {
	special := map[string]rune{"up": tea.KeyUp, "down": tea.KeyDown, "enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab}
	for _, k := range keys {
		msg := tea.KeyPressMsg{Text: k, Code: []rune(k)[0]}
		if code, ok := special[k]; ok {
			msg = tea.KeyPressMsg{Code: code}
		}
		drive(m, msg)
	}
}

func screen(m *model) string { return ansi.Strip(m.View().Content) }

func expect(t *testing.T, m *model, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(screen(m), part) {
			t.Fatalf("no %q in\n%s", part, screen(m))
		}
	}
}

func stepEvent(id, issue, title, status string) protocol.Event {
	return protocol.Event{Type: protocol.Step, ID: id, Issue: issue, Title: title, Status: status}
}

func TestRuns(t *testing.T) {
	f, c := serve(t)
	m := newModel(c)
	if screen(m) != "" {
		t.Fatal("drawn without a size")
	}
	drive(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	expect(t, m, "waiting for the server")
	drive(m, connectedMsg{})
	drive(m, m.loadStatus())
	drive(m, statusTickMsg{})
	drive(m, m.spin.Tick())
	m.Init()
	expect(t, m, "watching", "claude not found", "config", "quit")

	drive(m, stepEvent("1", "g/p#1", "implement", protocol.Running))
	drive(m, stepEvent("2", "g/p#2", "implement", protocol.Running))
	drive(m, stepEvent("3", "g/p#1", "CI", protocol.Running))
	for _, kind := range []string{"text", "tool", "result", "error", "log"} {
		drive(m, protocol.Event{Type: protocol.Output, Step: "3", Kind: kind, Text: kind + " \x1b[31mline\x07"})
	}
	drive(m, protocol.Event{Type: protocol.Output, Text: "from the server"})
	expect(t, m, "working", "g/p#1", "g/p#2", ansi.Strip(m.spin.View())+" CI · g/p#1", "▸ tool line", "result line")
	if m.steps[2].title != "CI" {
		t.Fatal("steps of an issue are not together")
	}

	drive(m, stepEvent("1", "g/p#1", "implement", protocol.Done))
	drive(m, stepEvent("2", "g/p#2", "implement", protocol.Failed))
	drive(m, stepEvent("3", "g/p#1", "CI", protocol.Aborted))
	expect(t, m, "✔", "✖", "⊘", "watching")

	drive(m, stepEvent("4", "g/p#1", "review", protocol.Running))
	press(m, "up", "k")
	expect(t, m, "✔ implement · g/p#1")
	press(m, "down", "j", "f")
	expect(t, m, ansi.Strip(m.spin.View())+" review · g/p#1")
	press(m, "tab", "g", "G", "up", "down", "tab")

	press(m, "r")
	if !f.refreshed {
		t.Fatal("r did not check for issues")
	}
	drive(m, refreshedMsg{errors.New("gone")})
	expect(t, m, "check: gone")

	press(m, "x")
	expect(t, m, "Press x again to abort the run of g/p#1")
	press(m, "x")
	if f.aborted != "g/p#1" {
		t.Fatal(f.aborted)
	}
	drive(m, abortedMsg{errors.New("no run")})
	expect(t, m, "abort: no run")

	drive(m, tea.MouseClickMsg{Button: tea.MouseLeft, X: 80, Y: 5})
	if !m.outputFocus {
		t.Fatal("click did not focus the output")
	}
	for y := range 20 {
		drive(m, tea.MouseClickMsg{Button: tea.MouseLeft, X: 3, Y: y})
	}
	drive(m, tea.MouseClickMsg{Button: tea.MouseRight, X: 3, Y: 3})
	drive(m, tea.MouseWheelMsg{Button: tea.MouseWheelUp})

	for i := range maxLines + 10 {
		m.current().append(fmt.Sprint(i))
	}
	if len(m.current().lines) != maxLines || elapsed(90*time.Second) != "1m30s" || elapsed(time.Second) != "1s" {
		t.Fatal(len(m.current().lines))
	}
	drive(m, disconnectedMsg{})
	expect(t, m, "waiting for the server")
	drive(m, connectedMsg{})
	if len(m.steps) != 1 {
		t.Fatal("steps kept across a reconnect")
	}
	press(m, "x")
	if m.confirmAbort != "" {
		t.Fatal("nothing to abort")
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"}); cmd() != (tea.QuitMsg{}) {
		t.Fatal("q does not quit")
	}
}

func TestResizeKeepsTheScrollPosition(t *testing.T) {
	m := newModel(newClient("/tmp/jj-nothing-here"))
	drive(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	for range 100 {
		m.apply(protocol.Event{Type: protocol.Output, Kind: "log", Text: "line"})
	}
	m.view.GotoTop()
	drive(m, tea.WindowSizeMsg{Width: 90, Height: 20})
	if m.view.AtBottom() {
		t.Fatal("jumped to the end")
	}
}

func TestStepTimes(t *testing.T) {
	m := newModel(newClient("/tmp/jj-nothing-here"))
	e := stepEvent("g/p#1/1", "g/p#1", "implement", protocol.Done)
	e.Started, e.Ended = 1_000, 91_000
	m.apply(e)
	if s := m.byID[e.ID]; elapsed(s.ended.Sub(s.started)) != "1m30s" {
		t.Fatal(s.started, s.ended)
	}
}

func TestTokens(t *testing.T) {
	m := newModel(newClient("/tmp/jj-nothing-here"))
	drive(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	first := stepEvent("1", "g/p#1", "implement", protocol.Running)
	drive(m, first)
	drive(m, stepEvent("2", "g/p#2", "review", protocol.Running))
	first.Tokens, first.Cost = 12_345, 0.421
	drive(m, first)
	expect(t, m, "$0.42  12.3k  0s", "review · g/p#2") // an update does not take the selection
	if dollars(0.001) != "<$0.01" || count(999) != "999" || count(999_950) != "1.0M" {
		t.Fatal(dollars(0.001), count(999), count(999_950))
	}
}

func TestNarrowListKeepsTheName(t *testing.T) {
	m := newModel(newClient("/tmp/jj-nothing-here"))
	drive(m, tea.WindowSizeMsg{Width: 80, Height: 20})
	e := stepEvent("1", "g/p#1", "implement", protocol.Running)
	e.Tokens, e.Cost = 12_345, 0.42
	drive(m, e)
	expect(t, m, "implement")
	if n := strings.Count(ansi.Strip(m.render()), "$0.42"); n != 1 {
		t.Fatal("the cost belongs in the pane title only:", n)
	}
	drive(m, tea.WindowSizeMsg{Width: 132, Height: 20})
	expect(t, m, "implement", "$0.42  12.3k")
	if n := strings.Count(ansi.Strip(m.render()), "$0.42  12.3k"); n != 2 {
		t.Fatal("not in both the list and the pane title:", n)
	}
}

func TestConfig(t *testing.T) {
	f, c := serve(t)
	m := newModel(c)
	drive(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	press(m, "c")
	expect(t, m, "Configuration", "scope", "claude", "60m", "enter save")

	press(m, "g", "enter")
	expect(t, m, "saved")
	if f.saved.Scope != "g" || f.saved.Harness != "claude" || f.saved.MaxRounds != 3 {
		t.Fatalf("%+v", f.saved)
	}
	press(m, "a", "d", "enter")
	drive(m, tea.PasteMsg{Content: "x"})
	// Ctrl+V answers with a message private to the input. Without a clipboard it
	// is an error that cannot be made up here.
	if kind := reflect.TypeOf(textinput.Paste()); kind.Kind() == reflect.String {
		pasted := reflect.New(kind).Elem()
		pasted.SetString("pasted")
		m.Update(pasted.Interface())
		if !strings.Contains(m.form.inputs[0].Value(), "pasted") {
			t.Fatal("not pasted:", m.form.inputs[0].Value())
		}
	}
	m.form.inputs[0].SetValue("bad")
	press(m, "enter")
	expect(t, m, "scope is wrong")
	m.form.inputs[4].SetValue("many")
	press(m, "enter")
	expect(t, m, "maxRounds must be a number")

	press(m, "up")
	expect(t, m, fields[len(fields)-1].hint)
	press(m, "tab")
	drive(m, tea.MouseClickMsg{Button: tea.MouseLeft, X: 3, Y: 3})
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); cmd() != (tea.QuitMsg{}) {
		t.Fatal("ctrl+c does not quit")
	}
	press(m, "esc")
	if m.form != nil {
		t.Fatal("still open")
	}
}

func TestConfigUnavailable(t *testing.T) {
	m := newModel(newClient("/tmp/jj-nothing-here"))
	drive(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	press(m, "c", "enter")
	expect(t, m, "connect")
	if m.form.loaded {
		t.Fatal("loaded")
	}
}

func TestFollow(t *testing.T) {
	_, c := serve(t)
	ctx, cancel := context.WithCancel(context.Background())
	var got []string
	follow(ctx, c, func(msg tea.Msg) {
		got = append(got, fmt.Sprintf("%T", msg))
		if len(got) == 6 { // connected, step and end of stream, twice
			cancel()
		}
	}, time.Millisecond)
	if strings.Join(got[:3], " ") != "main.connectedMsg protocol.Event main.disconnectedMsg" {
		t.Fatal(got)
	}
}

func TestRunProgram(t *testing.T) {
	_, c := serve(t)
	input, keys := io.Pipe()
	size := func() (int, int, error) { return 80, 24, nil }
	done := make(chan error)
	go func() {
		done <- run(context.Background(), c, size, tea.WithInput(input), tea.WithOutput(io.Discard))
	}()
	time.Sleep(700 * time.Millisecond)
	if _, err := keys.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not quit")
	}
}

func TestSymbols(t *testing.T) {
	for _, c := range []struct{ kind, text, want string }{
		{"log", "g/p#1: approved", "✔ g/p#1: approved"},
		{"log", "g/p#1: needs-human", "⚠ g/p#1: needs-human"},
		{"log", "g/p#1: implementing", "• g/p#1: implementing"},
		{"aborted", "context canceled", "⊘ context canceled"},
	} {
		if got := ansi.Strip(strings.Join(format(c.kind, c.text), "\n")); got != c.want {
			t.Errorf("format(%q, %q) = %q, want %q", c.kind, c.text, got, c.want)
		}
	}
}
