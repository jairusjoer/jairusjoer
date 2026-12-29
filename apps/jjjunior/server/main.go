// Command server runs coding agents on issues. It needs no terminal; clients
// talk to it over a Unix socket.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/api"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/config"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/loop"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/tracker"
)

func main() {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	// Asking for a hangup would undo nohup ignoring it.
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "jjjunior:", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	dir, err := protocol.DefaultDir()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("server", flag.ContinueOnError)
	flags.SetOutput(out)
	configPath := flags.String("config", "config.json", "configuration file")
	flags.StringVar(&dir, "dir", dir, "directory for clones, worktrees and the socket")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	// git runs inside clones, where a relative path would mean something else.
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}

	harnesses := harness.All()
	store, err := config.Load(*configPath, slices.Sorted(maps.Keys(harnesses)))
	if err != nil {
		return err
	}
	listener, unlock, err := listen(dir)
	if err != nil {
		return err
	}
	defer unlock()

	hub := api.NewHub()
	ask := func(h harness.Harness) tracker.Tracker {
		return tracker.Agent{Harness: h, Dir: filepath.Join(dir, "tracker")}
	}
	l := loop.New(store.Get, ask, harnesses, &git.Git{Root: dir}, func(e protocol.Event) {
		hub.Publish(e)
		logEvent(out, e)
	})
	server := &http.Server{
		Handler:           api.Handler(store, l, hub),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx }, // ends event streams
	}
	failed := make(chan error, 1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		failed <- server.Serve(listener)
		cancel()
	}()

	fmt.Fprintln(out, "listening on", listener.Addr())
	for _, warning := range l.Status().Warnings {
		fmt.Fprintln(out, "warning:", warning)
	}
	l.Run(ctx)

	shutdown, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if err := server.Shutdown(shutdown); err != nil {
		return err
	}
	if err := <-failed; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// listen opens the socket, readable by this user only. The lock keeps a second
// server away from the same clones and worktrees.
func listen(dir string) (net.Listener, func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "server.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, nil, err
	}
	unlock := func() { _ = lock.Close() }
	if err := lockFile(lock); err != nil {
		unlock()
		return nil, nil, fmt.Errorf("another server is using %s", dir)
	}
	socket := filepath.Join(dir, protocol.SocketName)
	_ = os.Remove(socket) // left over by a server that was killed
	listener, err := net.Listen("unix", socket)
	// Windows has no modes: there the directory's permissions protect the socket.
	if err == nil && runtime.GOOS != "windows" {
		err = os.Chmod(socket, 0o600)
	}
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return listener, unlock, nil
}

// logEvent writes what happens to the server's own output, without agent output.
func logEvent(out io.Writer, e protocol.Event) {
	switch {
	case e.Type == protocol.Step && e.Status == protocol.Running && (e.Tokens > 0 || e.Cost > 0):
		// Only new usage.
	case e.Type == protocol.Step:
		fmt.Fprintf(out, "%s %s: %s\n", e.Issue, e.Title, e.Status)
	case e.Step == "":
		fmt.Fprintln(out, e.Text)
	}
}
