// Command mock serves made-up runs, to check the TUI without issues or agents.
package main

import (
	"context"
	"flag"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/api"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/config"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/loop"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	socket := flag.String("socket", "dist/mock.sock", "socket to listen on")
	flag.Parse()
	if err := run(ctx, *socket, time.Second); err != nil {
		fmt.Fprintln(os.Stderr, "mock:", err)
		stop()
		os.Exit(1)
	}
}

// run serves the real API, with a loop that never polls, until ctx ends. The
// configuration lives in a temporary directory, so saving it changes nothing.
func run(ctx context.Context, socket string, every time.Duration) error {
	dir, err := os.MkdirTemp("", "jjjunior-mock")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	harnesses := harness.All()
	store, err := config.Load(filepath.Join(dir, "config.json"), slices.Sorted(maps.Keys(harnesses)))
	if err != nil {
		return err
	}
	c := store.Get()
	c.Scope, c.Harness = "demo/repo", "claude"
	if err := store.Save(c); err != nil {
		return err
	}

	hub := api.NewHub()
	seed(hub)
	l := loop.New(store.Get, nil, harnesses, &git.Git{Root: dir}, hub.Publish)

	// Cancelled by an abort, like a real run.
	work, abort := context.WithCancel(ctx)
	defer abort()
	mux := http.NewServeMux()
	mux.Handle("/", api.Handler(store, l, hub))
	// This loop never polls, so checking now is only said.
	mux.HandleFunc("POST /refresh", func(w http.ResponseWriter, _ *http.Request) {
		hub.Publish(protocol.Event{Type: protocol.Output, Kind: "log", Text: "checking for issues"})
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /issues/{id}/abort", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != live.Issue {
			http.Error(w, "no run for this issue", http.StatusNotFound)
			return
		}
		abort()
		w.WriteHeader(http.StatusNoContent)
	})

	_ = os.Remove(socket) // left over by a mock that was killed
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx }, // ends event streams
	}
	go play(work, hub, every)
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	if err := server.Serve(listener); ctx.Err() == nil {
		return err
	}
	return nil
}

// live is the step that keeps running.
var live = protocol.Event{Type: protocol.Step, ID: "demo/repo#3/1", Issue: "demo/repo#3", Title: "implement", Status: protocol.Running}

type line struct{ kind, text string }

// seed publishes one step for every status and one line for every kind of
// output.
func seed(hub *api.Hub) {
	hub.Publish(protocol.Event{Type: protocol.Output, Kind: "log", Text: "demo/repo#1: implementing"})
	hub.Publish(protocol.Event{Type: protocol.Output, Kind: "log", Text: "demo/repo#1: approved"})
	hub.Publish(protocol.Event{Type: protocol.Output, Kind: "log", Text: "demo/repo#2: needs-human"})
	hub.Publish(protocol.Event{Type: protocol.Output, Kind: "error", Text: "list issues: could not resolve host"})

	step := func(issue, n, title, status string, tokens int, lines ...line) {
		e := protocol.Event{Type: protocol.Step, ID: issue + "/" + n, Issue: issue, Title: title, Status: status, Tokens: tokens, Cost: float64(tokens) * 12e-6}
		hub.Publish(e)
		for _, l := range lines {
			hub.Publish(protocol.Event{Type: protocol.Output, Step: e.ID, Kind: l.kind, Text: l.text})
		}
	}
	step("demo/repo#1", "1", "implement", protocol.Done, 48_200,
		line{"text", "I will add the missing entry to the readme."},
		line{"tool", "Read README.md"},
		line{"result", "## Workspace\nApps live in apps/"},
		line{"tool", "Bash pnpm nx run demo:test"},
		line{"result", "12 tests passed"})
	step("demo/repo#1", "2", "CI", protocol.Done, 0, line{"success", "All checks passed."})
	step("demo/repo#2", "1", "implement", protocol.Failed, 1_250_000,
		line{"tool", "Bash pnpm nx run demo:build"},
		line{"error", "exit status 1\nsrc/index.ts(3,1): error TS1005: ';' expected"},
		line{"error", "claude: error_max_turns: gave up"})
	step("demo/repo#2", "2", "review", protocol.Aborted, 900, line{"text", "Reviewing the change."}, line{"aborted", "context canceled"})
	step(live.Issue, "1", live.Title, protocol.Running, 0, line{"text", "Working on a long task. Press x twice to abort it."})
}

// play adds to the running step, succeeding and failing in turn.
func play(ctx context.Context, hub *api.Hub, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	e := live
	for i := 1; ; i++ {
		select {
		case <-ctx.Done():
			e.Status = protocol.Aborted
			hub.Publish(e)
			return
		case <-ticker.C:
		}
		outcome := line{"result", "ok"}
		if i%2 == 0 {
			outcome = line{"error", "exit status 1"}
		}
		for _, l := range []line{{"tool", fmt.Sprintf("Bash check %d", i)}, outcome} {
			hub.Publish(protocol.Event{Type: protocol.Output, Step: e.ID, Kind: l.kind, Text: l.text})
		}
		e.Tokens += 1500
		e.Cost += 0.02
		hub.Publish(e)
	}
}
