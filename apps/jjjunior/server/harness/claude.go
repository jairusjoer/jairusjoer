package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/proc"
)

// Claude is Claude Code in print mode.
type Claude struct{}

// Available reports whether the CLI is installed. npm's Windows shim is a batch
// file, which cuts arguments such as the system prompt at the first newline.
func (Claude) Available() error {
	path, err := exec.LookPath("claude")
	if ext := strings.ToLower(filepath.Ext(path)); ext == ".cmd" || ext == ".bat" {
		return fmt.Errorf("%s is a batch file: install the native claude.exe", path)
	}
	if err != nil {
		return errors.New("claude not found on PATH")
	}
	return nil
}

// claudeLine is one line of --output-format stream-json.
type claudeLine struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Message struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Usage   struct {
			Input      int `json:"input_tokens"`
			CacheWrite int `json:"cache_creation_input_tokens"`
			Output     int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
	// ModelUsage is on the result line and includes subagents.
	ModelUsage map[string]struct {
		Input      int `json:"inputTokens"`
		CacheWrite int `json:"cacheCreationInputTokens"`
		Output     int `json:"outputTokens"`
	} `json:"modelUsage"`
	TotalCost        float64         `json:"total_cost_usd"` // on the result line
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

type claudeBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   map[string]any  `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

// Run implements Harness.
func (Claude) Run(ctx context.Context, req Request, events chan<- Event) (Result, error) {
	args := []string{
		"-p",
		"--output-format", "stream-json", "--verbose",
		"--json-schema", string(req.Schema),
		"--append-system-prompt", req.SystemPrompt,
		"--permission-mode", "auto",
	}
	// The implementer is unrestricted. These rules limit the other two against
	// mistakes; they are not a sandbox.
	switch req.Role {
	case Reviewer:
		// On Windows commands may go through PowerShell instead. The reviewer
		// must not take settings, hooks or MCP servers from the branch it is
		// judging.
		args = append(args, "--disallowedTools", "Edit", "Write", "NotebookEdit",
			"Bash(git push *)", "Bash(gh *)", "Bash(glab *)",
			"PowerShell(git push *)", "PowerShell(gh *)", "PowerShell(glab *)",
			"--setting-sources", "user", "--strict-mcp-config")
	case Tracker:
		args = append(args, "--disallowedTools", "Edit", "Write", "NotebookEdit", "Bash(git push *)", "PowerShell(git push *)")
	}

	var last claudeLine
	// A message spans several lines, each repeating its usage.
	used, total := map[string]int{}, 0
	cost := 0.0 // only result lines report it
	_, err := proc.Run(ctx, proc.Cmd{Dir: req.Dir, Stdin: req.Prompt, Line: func(line string) {
		var l claudeLine
		if json.Unmarshal([]byte(line), &l) != nil {
			return
		}
		if l.Type == "result" {
			last = l
			// The messages' output counts are partial; these are final.
			sum := 0
			for _, u := range l.ModelUsage {
				sum += u.Input + u.CacheWrite + u.Output
			}
			if sum > 0 {
				total = sum
			}
			cost = max(cost, l.TotalCost)
			if total > 0 || cost > 0 {
				events <- Event{Kind: "tokens", Tokens: total, Cost: cost}
			}
			return
		}
		u := l.Message.Usage
		if n := u.Input + u.CacheWrite + u.Output; n != used[l.Message.ID] {
			total += n - used[l.Message.ID]
			used[l.Message.ID] = n
			events <- Event{Kind: "tokens", Tokens: total, Cost: cost}
		}
		var blocks []claudeBlock
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				events <- Event{Kind: "text", Text: b.Text}
			case "tool_use":
				events <- Event{Kind: "tool", Text: describe(b.Name, b.Input)}
			case "tool_result":
				if text, ok := toolOutput(b.Content); ok {
					kind := "result"
					if b.IsError {
						kind = "error"
					}
					events <- Event{Kind: kind, Text: brief(text)}
				}
			}
		}
	}}, "claude", args...)

	switch {
	case last.IsError:
		return nil, fmt.Errorf("claude: %s: %s", last.Subtype, brief(last.Result))
	case err != nil:
		return nil, err
	case len(last.StructuredOutput) == 0:
		return nil, errors.New("claude ended without a result")
	}
	return last.StructuredOutput, nil
}

// toolOutput is the text of a tool result: a string, or a list of blocks.
func toolOutput(content json.RawMessage) (string, bool) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text, true
	}
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(content, &blocks) != nil {
		return "", false
	}
	var texts []string
	for _, b := range blocks {
		if b.Type == "text" {
			texts = append(texts, b.Text)
		}
	}
	return strings.Join(texts, "\n"), len(texts) > 0
}
