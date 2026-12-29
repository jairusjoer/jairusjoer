package api

import (
	"bufio"
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/config"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/loop"
)

func server(t *testing.T) (*httptest.Server, *Hub) {
	harnesses := harness.All()
	store, err := config.Load(filepath.Join(t.TempDir(), "config.json"), slices.Sorted(maps.Keys(harnesses)))
	if err != nil {
		t.Fatal(err)
	}
	hub := NewHub()
	l := loop.New(store.Get, nil, harnesses, &git.Git{Root: t.TempDir()}, hub.Publish)
	s := httptest.NewServer(Handler(store, l, hub))
	t.Cleanup(s.Close)
	return s, hub
}

func call(t *testing.T, s *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
	res, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

func TestEndpoints(t *testing.T) {
	s, _ := server(t)
	for _, test := range []struct {
		method, path, body string
		status             int
		contains           string
	}{
		{"GET", "/status", "", 200, `"missing":["scope","harness"]`},
		{"GET", "/config", "", 200, `"triggerLabel":"jjjunior"`},
		{"GET", "/issues", "", 200, "[]"},
		{"PUT", "/config", `{"scope":"g"}`, 200, `"scope":"g"`},
		{"PUT", "/config", `{"maxRounds":5}`, 200, `"scope":"g"`},
		{"PUT", "/config", `{"maxRounds":0}`, 400, "at least 1"},
		{"PUT", "/config", `{"model":"x"}`, 400, "unknown field"},
		{"POST", "/refresh", "", 204, ""},
		{"POST", "/issues/g%2Fp%231/abort", "", 404, "no run"},
	} {
		status, body := call(t, s, test.method, test.path, test.body)
		if status != test.status || !strings.Contains(body, test.contains) {
			t.Error(test.method, test.path, test.body, status, body)
		}
	}
}

func TestEvents(t *testing.T) {
	s, hub := server(t)
	step := func(id, status string) protocol.Event {
		return protocol.Event{Type: protocol.Step, ID: id, Status: status}
	}
	hub.Publish(protocol.Event{Type: protocol.Output, Text: "started"})
	hub.Publish(step("a", protocol.Running))
	hub.Publish(protocol.Event{Type: protocol.Output, Step: "a", Text: "one"})
	hub.Publish(step("a", protocol.Done))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", s.URL+"/events", nil)
	res, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	lines := bufio.NewScanner(res.Body)
	read := func() string {
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				return data
			}
		}
		t.Fatal("stream ended")
		return ""
	}
	for _, want := range []string{"started", `"status":"done"`, "one"} {
		if got := read(); !strings.Contains(got, want) {
			t.Fatal(got, want)
		}
	}
	hub.Publish(step("b", protocol.Running))
	if got := read(); !strings.Contains(got, `"id":"b"`) {
		t.Fatal(got)
	}
}

func TestHubLimits(t *testing.T) {
	hub := NewHub()
	_, slow, stop := hub.Subscribe()
	defer stop()
	hub.Publish(protocol.Event{Type: protocol.Step, ID: "running", Status: protocol.Running})
	for i := range maxSteps + 5 {
		hub.Publish(protocol.Event{Type: protocol.Step, ID: strconv.Itoa(i), Status: protocol.Done})
	}
	for range maxOutput + 5 {
		hub.Publish(protocol.Event{Type: protocol.Output, Step: "running", Text: "x"})
	}
	backlog, _, stopSecond := hub.Subscribe()
	stopSecond()
	if len(backlog) != maxSteps+maxOutput || backlog[0].ID != "running" {
		t.Fatal(len(backlog), backlog[0])
	}
	received := 0
	for range slow { // closed because it fell behind
		received++
	}
	if received != 1024 {
		t.Fatal(received)
	}
}
