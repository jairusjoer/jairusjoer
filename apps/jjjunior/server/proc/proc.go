// Package proc runs external programs.
package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Cmd describes one program run.
type Cmd struct {
	Dir   string
	Stdin string
	Env   []string     // added to the server's environment
	Line  func(string) // if set, receives stdout line by line instead of it being returned
}

// Run runs a program without a terminal: there is nobody to answer a prompt, so
// asking for one has to fail. The program and everything it started are killed
// when ctx is cancelled and again once it exits, so that nothing is left behind.
func Run(ctx context.Context, c Cmd, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = c.Dir
	if c.Env != nil {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	cmd.Stdin = strings.NewReader(c.Stdin)
	cmd.WaitDelay = 5 * time.Second

	var stdout, stderr bytes.Buffer
	lines := &lineWriter{line: c.Line}
	cmd.Stdout = io.Writer(&stdout)
	if c.Line != nil {
		cmd.Stdout = lines
	}
	cmd.Stderr = &stderr

	err := run(cmd)
	lines.flush()
	switch {
	case ctx.Err() != nil:
		err = context.Cause(ctx)
	case errors.Is(err, exec.ErrWaitDelay): // exited fine, but a child held the pipes
		err = nil
	}
	if err != nil {
		detail := stderr.String()
		if detail == "" {
			detail = stdout.String()
		}
		return stdout.Bytes(), fmt.Errorf("%s: %w: %s", name, err, tail(strings.TrimSpace(detail), 1000))
	}
	return stdout.Bytes(), nil
}

func tail(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}

type lineWriter struct {
	line    func(string)
	pending []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		i := bytes.IndexByte(w.pending, '\n')
		if i < 0 {
			return len(p), nil
		}
		w.line(string(w.pending[:i]))
		w.pending = w.pending[i+1:]
	}
}

func (w *lineWriter) flush() {
	if w.line != nil && len(w.pending) > 0 {
		w.line(string(w.pending))
		w.pending = nil
	}
}
