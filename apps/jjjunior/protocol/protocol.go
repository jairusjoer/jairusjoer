// Package protocol holds the JSON types shared by the server and its clients.
package protocol

// Config is the server's configuration, as stored and as served.
type Config struct {
	Assignee     string `json:"assignee"` // empty: the signed-in user
	TriggerLabel string `json:"triggerLabel"`
	MaxRounds    int    `json:"maxRounds"`
	Parallel     int    `json:"parallel"`
	Timeout      string `json:"timeout"`
	Harness      string `json:"harness"`
	Scope        string `json:"scope"`
}

// Status is what a client needs to tell the user about the server.
type Status struct {
	Warnings  []string `json:"warnings"`
	Missing   []string `json:"missing"`   // config keys needed before anything runs
	Harnesses []string `json:"harnesses"` // defined harnesses found on PATH
}

// Issue is an eligible issue and where it stands.
type Issue struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Lane      string `json:"lane"`
	Round     int    `json:"round"`
	ChangeURL string `json:"changeUrl,omitempty"`
	Running   bool   `json:"running"`
}

// Event types.
const (
	Step   = "step"
	Output = "output"
)

// Step statuses.
const (
	Running = "running"
	Done    = "done"
	Failed  = "failed"
	Aborted = "aborted"
)

// Event is a step changing or a piece of output. Output without a step belongs
// to the server itself.
type Event struct {
	Type   string  `json:"type"`
	ID     string  `json:"id,omitempty"`     // step
	Issue  string  `json:"issue,omitempty"`  // step
	Title  string  `json:"title,omitempty"`  // step
	Status string  `json:"status,omitempty"` // step
	Tokens int     `json:"tokens,omitempty"` // step: used so far, without cache reads
	Cost   float64 `json:"cost,omitempty"`   // step: US dollars, once the agent reports it
	// Unix milliseconds, so that a client attaching late shows the right times.
	Started int64  `json:"started,omitempty"` // step
	Ended   int64  `json:"ended,omitempty"`   // step
	Step    string `json:"step,omitempty"`    // output
	Kind    string `json:"kind,omitempty"`    // output: text, tool, result, success, log, error, aborted
	Text    string `json:"text,omitempty"`    // output
}
