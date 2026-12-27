package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

type buffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// short returns a directory short enough to hold a Unix socket.
func short(t *testing.T) string {
	dir, err := os.MkdirTemp("/tmp", "jj")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestRun(t *testing.T) {
	dir := short(t)
	args := []string{"--dir", dir, "--config", filepath.Join(dir, "config.json")}
	ctx, cancel := context.WithCancel(context.Background())
	out := &buffer{}
	done := make(chan error)
	go func() { done <- run(ctx, args, out) }()

	socket := filepath.Join(dir, protocol.SocketName)
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	var res *http.Response
	var err error
	for range 200 {
		if res, err = client.Get("http://x/events"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err, out)
	}
	defer func() { _ = res.Body.Close() }()
	if info, err := os.Stat(socket); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}
	if err := run(ctx, args, io.Discard); err == nil || !strings.Contains(err.Error(), "another server") {
		t.Fatal(err)
	}

	cancel() // an open event stream must not hold up the shutdown
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not stop")
	}
	if !strings.Contains(out.String(), "warning: set provider, scope, harness") {
		t.Fatal(out)
	}
}

func TestRunFails(t *testing.T) {
	ctx := context.Background()
	dir := short(t)
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"-h"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--nope"},
		{"--config", bad},
		{"--dir", bad, "--config", filepath.Join(dir, "none")},
		{"--dir", filepath.Join(dir, strings.Repeat("long", 40)), "--config", filepath.Join(dir, "none")},
	} {
		if err := run(ctx, args, io.Discard); err == nil {
			t.Error(args)
		}
	}
}

func TestPrint(t *testing.T) {
	out := &buffer{}
	print(out, protocol.Event{Type: protocol.Step, Issue: "g/p#1", Title: "review", Status: "done"})
	print(out, protocol.Event{Type: protocol.Step, Status: protocol.Running, Tokens: 5})
	print(out, protocol.Event{Type: protocol.Output, Text: "server says"})
	print(out, protocol.Event{Type: protocol.Output, Step: "s", Text: "agent says"})
	if out.String() != "g/p#1 review: done\nserver says\n" {
		t.Fatal(out)
	}
}
