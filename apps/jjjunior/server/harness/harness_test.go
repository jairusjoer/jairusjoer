package harness

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/internal/testenv"
)

func TestMain(m *testing.M) {
	testenv.Main()
	os.Exit(m.Run())
}

// nameOf is the key a harness is listed under, which is also its binary.
func nameOf(h Harness) string {
	for name, listed := range All() {
		if listed == h {
			return name
		}
	}
	return ""
}

// run puts a shell script in place of the CLI and runs the harness.
func run(t *testing.T, h Harness, script string, req Request) (string, []Event, error) {
	t.Helper()
	dir := t.TempDir()
	testenv.Install(t, dir, nameOf(h), script)
	if err := h.Available(); err != nil {
		t.Fatal(err)
	}
	events := make(chan Event, 100)
	req.Dir = dir
	result, err := h.Run(context.Background(), req, events)
	close(events)
	var all []Event
	for e := range events {
		all = append(all, e)
	}
	return string(result), all, err
}

// emit prints the lines verbatim.
func emit(lines ...string) string {
	return "cat <<'EOF'\n" + strings.Join(lines, "\n") + "\nEOF\n"
}

// answer is an OpenCode text line holding text.
func answer(text string) string {
	data, _ := json.Marshal(map[string]any{"type": "text", "part": map[string]string{"text": text}})
	return string(data)
}

func TestClaude(t *testing.T) {
	script := `echo "$@" > args; cat > prompt
` + emit(
		"not json",
		`{"type":"system"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","name":"Bash","input":{"command":"ls"}},{"type":"tool_use","name":"Other","input":{}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"a\nb\nc\nd\ne\nf"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"denied","is_error":true}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":"listed"},{"type":"image"}],"is_error":true}]}}`,
		`{"type":"assistant","message":{"id":"a","usage":{"input_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":99,"output_tokens":3}}}`,
		`{"type":"assistant","message":{"id":"a","usage":{"input_tokens":1,"cache_creation_input_tokens":2,"output_tokens":3}}}`,
		`{"type":"assistant","message":{"id":"b","usage":{"output_tokens":4}}}`,
		`{"type":"result","structured_output":{"ok":true},"modelUsage":{"m":{"inputTokens":1,"cacheCreationInputTokens":2,"cacheReadInputTokens":99,"outputTokens":20}},"total_cost_usd":0.25}`,
		`{"type":"assistant","message":{"id":"c","usage":{"output_tokens":2}}}`,
	) + "grep -q 'git push' args && grep -q 'PowerShell(gh' args && grep -q 'setting-sources user' args && grep -q 'strict-mcp-config' args && grep -q 'Edit Write' args && grep -q 'Bash(glab' args && grep -q task prompt\n"
	result, events, err := run(t, Claude{}, script, Request{Prompt: "task", Schema: json.RawMessage("{}"), Role: Reviewer})
	if err != nil || result != `{"ok":true}` {
		t.Fatal(result, err)
	}
	want := []Event{{Kind: "text", Text: "hi"}, {Kind: "tool", Text: "Bash ls"}, {Kind: "tool", Text: "Other"}, {Kind: "result", Text: "a\nb\nc\nd\ne\n…"},
		{Kind: "error", Text: "denied"}, {Kind: "error", Text: "listed"}, {Kind: "tokens", Tokens: 6}, {Kind: "tokens", Tokens: 10}, {Kind: "tokens", Tokens: 23, Cost: 0.25}, {Kind: "tokens", Tokens: 25, Cost: 0.25}}
	if !slices.Equal(events, want) {
		t.Fatalf("%+v", events)
	}

	for script, want := range map[string]string{
		emit(`{"type":"result","is_error":true,"subtype":"limit","result":"spent"}`) + "exit 1": "limit: spent",
		"echo broken >&2; exit 1": "broken",
		emit(`{"type":"result"}`): "without a result",
	} {
		if _, _, err := run(t, Claude{}, script, Request{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(want, err)
		}
	}
}

func TestOpenCode(t *testing.T) {
	fence := strings.Repeat(string(rune(96)), 3)
	script := `printf %s "$OPENCODE_CONFIG_CONTENT" > config; cat > prompt
` + emit(
		"not json",
		`{"type":"step_start"}`,
		`{"type":"error","error":{"message":"passing"}}`,
		`{"type":"tool_use","part":{"tool":"shell","state":{"input":{"command":"ls"},"output":"a"}}}`,
		`{"type":"tool_use","part":{"tool":"edit","state":{"input":{"path":"a"},"error":"denied"}}}`,
		`{"type":"step_finish","part":{"tokens":{"input":5,"output":1,"reasoning":2,"cache":{"read":99,"write":3}},"cost":0.5}}`,
		`{"type":"step_start"}`,
		answer("Done {sort of}.\n"+fence+"json\n{\"ok\":{\"a\":1}}\n"+fence),
		`{"type":"step_finish"}`,
	) + `grep -q '"edit"' config && grep -q '"subagent"' config && grep -q 'git push' config && grep -q 'gh \*' config && grep -q 'glab \*' config && test "$OPENCODE_DISABLE_PROJECT_CONFIG" = 1 && grep -q role prompt && grep -q shape prompt
`
	req := Request{SystemPrompt: "role", Schema: json.RawMessage(`"shape"`), Role: Reviewer}
	result, events, err := run(t, OpenCode{}, script, req)
	if err != nil || result != `{"ok":{"a":1}}` {
		t.Fatal(result, err)
	}
	if len(events) != 7 || events[5] != (Event{Kind: "tokens", Tokens: 11, Cost: 0.5}) || events[2] != (Event{Kind: "result", Text: "a"}) || events[4] != (Event{Kind: "error", Text: "denied"}) {
		t.Fatalf("%+v", events)
	}

	writable := `printf %s "$OPENCODE_CONFIG_CONTENT" > config; ! grep -q deny config || exit 1
` + emit(answer("{}"))
	if result, _, err := run(t, OpenCode{}, writable, Request{}); err != nil || result != "{}" {
		t.Fatal(result, err)
	}
	for script, want := range map[string]string{
		emit(`{"type":"retry","error":{"message":"unloaded"}}`):           "unloaded",
		emit(`{"type":"error","error":{"message":"no auth"}}`) + "exit 1": "no auth",
		emit(answer("no object {")):                                       "without a JSON result",
		"exit 1":                                                          "exit status 1",
	} {
		if _, _, err := run(t, OpenCode{}, script, Request{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(want, err)
		}
	}
}

// The implementer may edit, push and open the change.
func TestImplementerIsUnrestricted(t *testing.T) {
	script := `echo "$@" > args; ! grep -q disallowedTools args || exit 1
` + emit(`{"type":"result","structured_output":{}}`)
	if _, _, err := run(t, Claude{}, script, Request{}); err != nil {
		t.Error(err)
	}
}

// The tracker may use the service's CLI, but not edit files or push.
func TestTracker(t *testing.T) {
	claude := `echo "$@" > args; grep -q 'git push' args && ! grep -q glab args && grep -q NotebookEdit args || exit 1
` + emit(`{"type":"result","structured_output":{}}`)
	if _, _, err := run(t, Claude{}, claude, Request{Role: Tracker}); err != nil {
		t.Error(err)
	}
	opencode := `printf %s "$OPENCODE_CONFIG_CONTENT" > config; grep -q 'git push' config && grep -q '"edit"' config && ! grep -q glab config || exit 1
` + emit(answer("{}"))
	if _, _, err := run(t, OpenCode{}, opencode, Request{Role: Tracker}); err != nil {
		t.Error(err)
	}
}

func TestDefined(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for name, h := range All() {
		if h.Available() == nil {
			t.Error(name)
		}
	}
	long := brief(strings.Repeat("é", 300))
	if len([]rune(long)) != 201 {
		t.Error(len(long))
	}
}
