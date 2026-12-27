package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/proc"
)

// OpenCode is `opencode run`.
type OpenCode struct{}

// Name is the config value selecting this harness.
func (OpenCode) Name() string { return "opencode" }

// Available reports whether the CLI is installed.
func (OpenCode) Available() error { return available("opencode") }

// opencodeLine is one line of --format json.
type opencodeLine struct {
	Type string `json:"type"`
	Part struct {
		Text   string `json:"text"`
		Tool   string `json:"tool"`
		Reason string `json:"reason"`
		Tokens struct {
			Input     int `json:"input"`
			Output    int `json:"output"`
			Reasoning int `json:"reasoning"`
			Cache     struct {
				Write int `json:"write"`
			} `json:"cache"`
		} `json:"tokens"` // of one step
		State struct {
			Input  map[string]any `json:"input"`
			Output string         `json:"output"`
			Error  any            `json:"error"`
		} `json:"state"`
	} `json:"part"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// The agent jjjunior defines for its runs. OpenCode has no flag for read-only,
// but an agent can be denied the edit tools.
const opencodeAgent = "jjjunior"

func opencodeConfig(readOnly bool) (string, error) {
	deny := func(action, resource string) map[string]string {
		return map[string]string{"action": action, "resource": resource, "effect": "deny"}
	}
	// Publishing is jjjunior's job. These rules limit mistakes; they are not a
	// sandbox.
	var permissions []map[string]string
	// Also behind a plugin that routes commands through a proxy.
	for _, command := range []string{"git push *", "gh *", "glab *"} {
		permissions = append(permissions, deny("shell", command), deny("shell", "rtk "+command))
	}
	// A subagent has its own permissions, without any of these.
	permissions = append(permissions, deny("subagent", "*"))
	if readOnly {
		permissions = append(permissions, deny("edit", "*"))
	}
	agent := map[string]any{"mode": "primary", "permissions": permissions}
	config, err := json.Marshal(map[string]any{"agents": map[string]any{opencodeAgent: agent}})
	return string(config), err
}

// Run implements Harness. OpenCode has neither a system prompt nor a schema
// flag, so both are part of the message.
func (OpenCode) Run(ctx context.Context, req Request, events chan<- Event) (Result, error) {
	config, err := opencodeConfig(req.ReadOnly)
	if err != nil {
		return nil, err
	}
	env := []string{"OPENCODE_CONFIG_CONTENT=" + config}
	if req.ReadOnly {
		// The reviewer must not take config or plugins from the branch it is
		// judging.
		env = append(env, "OPENCODE_DISABLE_PROJECT_CONFIG=1")
	}
	prompt := req.SystemPrompt + "\n\n" + req.Prompt +
		"\n\nEnd with your final answer as a single JSON object matching this schema, with nothing after it:\n" + string(req.Schema)

	var answer strings.Builder // text of the latest step
	var failure string
	total := 0
	_, err = proc.Run(ctx, proc.Cmd{
		Dir:   req.Dir,
		Stdin: prompt,
		Env:   env,
		Line: func(line string) {
			var l opencodeLine
			if json.Unmarshal([]byte(line), &l) != nil {
				return
			}
			switch l.Type {
			case "step_start":
				answer.Reset()
			case "text":
				answer.WriteString(l.Part.Text)
				if text := strings.TrimSpace(l.Part.Text); text != "" {
					events <- Event{Kind: "text", Text: text}
				}
			case "tool_use":
				events <- Event{Kind: "tool", Text: describe(l.Part.Tool, l.Part.State.Input)}
				if l.Part.State.Error != nil {
					events <- Event{Kind: "error", Text: brief(fmt.Sprint(l.Part.State.Error))}
				} else {
					events <- Event{Kind: "result", Text: brief(l.Part.State.Output)}
				}
			case "step_finish":
				failure = "" // a step that finished has recovered from earlier errors
				t := l.Part.Tokens
				if n := t.Input + t.Output + t.Reasoning + t.Cache.Write; n > 0 {
					total += n
					events <- Event{Kind: "tokens", Tokens: total}
				}
			case "error", "retry":
				failure = l.Error.Message
				events <- Event{Kind: "error", Text: brief(failure)}
			}
		},
	}, "opencode", "run", "--standalone", "--auto", "--format", "json", "--agent", opencodeAgent)

	switch {
	case failure != "": // says more than the exit status
		return nil, errors.Join(fmt.Errorf("opencode: %s", brief(failure)), err)
	case err != nil:
		return nil, err
	}
	result := lastObject(answer.String())
	if result == nil {
		return nil, errors.New("opencode ended without a JSON result")
	}
	return result, nil
}

// lastObject returns the JSON object that text ends with, allowing for a
// closing code fence, or nil.
func lastObject(text string) Result {
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "```"))
	for i := 0; i < len(text); i++ {
		if text[i] == '{' && json.Valid([]byte(text[i:])) {
			return Result(text[i:])
		}
	}
	return nil
}
