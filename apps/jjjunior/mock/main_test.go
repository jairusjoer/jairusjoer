package main

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	// Socket paths are short; t.TempDir can be too long for them.
	dir, err := os.MkdirTemp("/tmp", "mock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "mock.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- run(ctx, socket, time.Millisecond) }()

	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	abort := func(issue string) int {
		for {
			res, err := client.Post("http://mock/issues/"+issue+"/abort", "", http.NoBody)
			if err == nil {
				_ = res.Body.Close()
				return res.StatusCode
			}
			if ctx.Err() != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Millisecond)
		}
	}
	if code := abort("other"); code != http.StatusNotFound {
		t.Fatal(code)
	}
	res, err := client.Get("http://mock/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	events := bufio.NewReader(res.Body)
	// until reads events until one holds part.
	until := func(part string) {
		for {
			line, err := events.ReadString('\n')
			if strings.Contains(line, part) {
				return
			}
			if err != nil {
				t.Fatal(part, err)
			}
		}
	}
	until("Bash check 2")
	if code := abort("demo%2Frepo%233"); code != http.StatusNoContent {
		t.Fatal(code)
	}
	until(`"id":"demo/repo#3/1","issue":"demo/repo#3","title":"implement","status":"aborted"`)

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), filepath.Join(dir, "missing", "mock.sock"), time.Second); err == nil {
		t.Fatal("listened in a missing directory")
	}
}
