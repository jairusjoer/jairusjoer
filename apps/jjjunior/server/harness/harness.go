// Package harness is the boundary to the coding agents.
package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

// Request is one agent call. There is no model: each harness uses its default.
type Request struct {
	Dir          string
	SystemPrompt string
	Prompt       string
	Schema       json.RawMessage // JSON schema of the result
	Role         Role
}

// Role is what an agent is there for, and so what it may do.
type Role int

// The roles.
const (
	Implementer Role = iota // unrestricted
	Reviewer                // reads and tests: no edits, pushes or service access
	Tracker                 // reads and writes issues: no edits or pushes
)

// Event is a piece of agent output, or the call's usage.
type Event struct {
	Kind string // text, tool, result, error or tokens
	Text string
	// Tokens is what the call has used so far: input, output and cache writes.
	// Cache reads are left out, as every turn repeats them.
	Tokens int
	Cost   float64 // US dollars, as far as the agent reports it
}

// Result is the agent's JSON answer. The caller validates it.
type Result = json.RawMessage

// Harness is implemented once per coding agent.
type Harness interface {
	Available() error // binary found on PATH
	// Run runs one agent to completion. Cancelling ctx kills its process
	// group. Events are sent while it runs; the channel is not closed.
	Run(ctx context.Context, req Request, events chan<- Event) (Result, error)
}

// All lists the defined harnesses by the config value selecting each.
func All() map[string]Harness {
	return map[string]Harness{"claude": Claude{}, "opencode": OpenCode{}}
}

func available(binary string) error {
	if _, err := exec.LookPath(binary); err != nil {
		return fmt.Errorf("%s not found on PATH", binary)
	}
	return nil
}

// brief shortens tool input and output to what is worth showing.
func brief(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	more := ""
	if len(lines) > 5 {
		lines, more = lines[:5], "\n…"
	}
	for i, line := range lines {
		if runes := []rune(line); len(runes) > 200 {
			lines[i] = string(runes[:200]) + "…"
		}
	}
	return strings.Join(lines, "\n") + more
}

// describe renders a tool call: its name and most telling argument.
func describe(tool string, input map[string]any) string {
	for _, key := range []string{"command", "file_path", "filePath", "path", "pattern", "description", "code"} {
		if value, ok := input[key].(string); ok {
			return brief(tool + " " + value)
		}
	}
	return tool
}
