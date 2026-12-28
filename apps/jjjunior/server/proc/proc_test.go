package proc

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	ctx := context.Background()
	out, err := Run(ctx, Cmd{Stdin: "in", Env: []string{"X=1"}, Dir: t.TempDir()}, "sh", "-c", "cat; echo $X")
	if err != nil || string(out) != "in1\n" {
		t.Fatalf("%q %v", out, err)
	}

	var lines []string
	_, err = Run(ctx, Cmd{Line: func(l string) { lines = append(lines, l) }}, "sh", "-c", "printf 'a\\nb'")
	if err != nil || strings.Join(lines, ",") != "a,b" {
		t.Fatalf("%v %v", lines, err)
	}

	// A child that outlives the program neither fails the run nor survives it.
	if _, err := Run(ctx, Cmd{}, "sh", "-c", "sleep 30 & exit 0"); err != nil {
		t.Fatal(err)
	}

	for script, want := range map[string]string{"echo bad >&2; exit 1": "bad", "echo out; exit 1": "out"} {
		if _, err := Run(ctx, Cmd{}, "sh", "-c", script); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
	}
	if _, err := Run(ctx, Cmd{}, "sh", "-c", "head -c 3000 /dev/zero | tr '\\0' x; exit 1"); len(err.Error()) > 1100 {
		t.Fatal(len(err.Error()))
	}
	if _, err := Run(ctx, Cmd{}, "no-such-program"); err == nil {
		t.Fatal("expected an error")
	}

	// Nothing can be asked on a terminal. Windows has a hidden console instead.
	if _, err := Run(ctx, Cmd{}, "sh", "-c", ": </dev/tty"); err == nil && runtime.GOOS != "windows" {
		t.Fatal("has a terminal")
	}

	why := errors.New("enough")
	cancelled, cancel := context.WithCancelCause(ctx)
	time.AfterFunc(50*time.Millisecond, func() { cancel(why) })
	started := time.Now()
	if _, err := Run(cancelled, Cmd{}, "sh", "-c", "sleep 30; true"); !errors.Is(err, why) || time.Since(started) > 3*time.Second {
		t.Fatal(err)
	}
}
