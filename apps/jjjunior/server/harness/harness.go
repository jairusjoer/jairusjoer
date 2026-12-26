// Package harness is the boundary to the coding agents.
package harness

import (
	"context"
	"encoding/json"
)

// Request is one agent call. There is no model: each harness uses its default.
type Request struct {
	Dir          string
	SystemPrompt string
	Prompt       string
	Schema       json.RawMessage // JSON schema of the result
	ReadOnly     bool
}

// Event is a piece of agent output.
type Event struct {
	Kind string
	Text string
}

// Result is the agent's JSON answer. The caller validates it.
type Result = json.RawMessage

// Harness is implemented once per coding agent. Cancelling the context of Run
// must kill the agent's process group.
type Harness interface {
	Name() string
	Available() error // binary found on PATH
	Run(ctx context.Context, req Request, events chan<- Event) (Result, error)
}
