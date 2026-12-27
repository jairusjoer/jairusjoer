// Command tui shows the server's runs in a two-pane terminal UI and edits its
// configuration. Quitting it leaves the runs going.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

func main() {
	dir, err := protocol.DefaultDir()
	socket := flag.String("socket", filepath.Join(dir, protocol.SocketName), "the server's socket")
	flag.Parse()
	if err == nil {
		err = open(*socket)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tui:", err)
		os.Exit(1)
	}
}

// open draws on the controlling terminal itself: task runners such as Nx pipe
// stdin and stdout.
func open(socket string) error {
	in, out, err := tea.OpenTTY()
	if err != nil {
		return err
	}
	defer func() { _, _ = in.Close(), out.Close() }()
	size := func() (int, int, error) { return term.GetSize(out.Fd()) }
	return run(context.Background(), newClient(socket), size, tea.WithInput(in), tea.WithOutput(out))
}

func run(ctx context.Context, c *client, size func() (int, int, error), options ...tea.ProgramOption) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	program := tea.NewProgram(newModel(c), append(options, tea.WithContext(ctx))...)
	// Send blocks until the program reads and returns once it has ended.
	go follow(ctx, c, program.Send, time.Second)
	go watchSize(ctx, size, program.Send, 500*time.Millisecond)
	_, err := program.Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return nil
	}
	return err
}

// follow keeps an event stream open, reconnecting when it ends.
func follow(ctx context.Context, c *client, send func(tea.Msg), retry time.Duration) {
	for ctx.Err() == nil {
		err := c.events(ctx,
			func() { send(connectedMsg{}) },
			func(e protocol.Event) { send(e) })
		send(disconnectedMsg{err})
		select {
		case <-ctx.Done():
		case <-time.After(retry):
		}
	}
}

// watchSize reports size changes. Inside the Nx TUI no resize signal arrives,
// so the terminal has to be asked.
func watchSize(ctx context.Context, size func() (int, int, error), send func(tea.Msg), every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	var last tea.WindowSizeMsg
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		width, height, err := size()
		if now := (tea.WindowSizeMsg{Width: width, Height: height}); err == nil && now != last {
			last = now
			send(now)
		}
	}
}
