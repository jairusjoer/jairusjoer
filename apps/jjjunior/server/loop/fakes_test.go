package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/provider"
)

func TestMain(m *testing.M) {
	for key, value := range map[string]string{
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com", "GIT_COMMITTER_NAME": "t",
		"GIT_COMMITTER_EMAIL": "t@example.com", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
	} {
		_ = os.Setenv(key, value)
	}
	os.Exit(m.Run())
}

func sh(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		panic(fmt.Sprintf("git %v: %s", args, out))
	}
	return strings.TrimSpace(string(out))
}

// fake is a provider whose repository is a local bare one.
type fake struct {
	mu       sync.Mutex
	origin   string
	issues   []provider.Issue
	comments map[int][]provider.Comment
	changes  map[string]bool // branch → open
	created  int
	ci       []provider.CI // answers in turn; passed once used up
	fail     map[string]error
	moves    []string
	clock    int
	merged   string // head of a merged change
	lost     bool   // comments are saved but reported as failed
}

func newFake(t *testing.T) *fake {
	root := t.TempDir()
	origin, seed := filepath.Join(root, "origin.git"), filepath.Join(root, "seed")
	sh(root, "init", "--bare", "-b", "main", origin)
	sh(root, "init", "-b", "main", seed)
	sh(seed, "commit", "--allow-empty", "-m", "init")
	sh(seed, "push", origin, "main")
	return &fake{
		origin: origin, comments: map[int][]provider.Comment{}, changes: map[string]bool{}, fail: map[string]error{},
		issues: []provider.Issue{{Repo: "g/p", Number: 1, Title: "Do it", Body: "please", Assignees: []string{"me"}, Labels: []string{"jjjunior"}}},
	}
}

func (f *fake) lock(method string) (func(), error) {
	f.mu.Lock()
	return f.mu.Unlock, f.fail[method]
}

func (f *fake) add(number int, body string, own bool) {
	f.clock++
	f.comments[number] = append(f.comments[number], provider.Comment{Author: "me", Own: own, Body: body, CreatedAt: time.Unix(int64(f.clock), 0)})
}

func (f *fake) say(body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.add(1, body, false)
}

func (f *fake) posted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.comments[1] {
		if m, ok := parseMarker(c.Body); ok && c.Own {
			out = append(out, string(m.State))
		}
	}
	return out
}

func (f *fake) User(context.Context) (string, error) {
	done, err := f.lock("User")
	defer done()
	return "me", err
}

func (f *fake) Issues(context.Context, string, string, string) ([]provider.Issue, error) {
	done, err := f.lock("Issues")
	defer done()
	var open []provider.Issue
	for _, i := range f.issues {
		if !i.Closed {
			open = append(open, i)
		}
	}
	return open, err
}

func (f *fake) Issue(_ context.Context, _ string, number int) (provider.Issue, error) {
	done, err := f.lock("Issue")
	defer done()
	return f.issues[number-1], err
}

func (f *fake) Repo(context.Context, string) (provider.Repo, error) {
	done, err := f.lock("Repo")
	defer done()
	return provider.Repo{CloneURL: f.origin, DefaultBranch: "main"}, err
}

func (f *fake) Comments(_ context.Context, i provider.Issue, _ *provider.Change) ([]provider.Comment, error) {
	done, err := f.lock("Comments")
	defer done()
	return append([]provider.Comment{}, f.comments[i.Number]...), err
}

func (f *fake) Comment(_ context.Context, i provider.Issue, body string) error {
	done, err := f.lock("Comment")
	defer done()
	if err == nil {
		f.add(i.Number, body, true)
		if f.lost {
			err = errors.New("response lost")
		}
	}
	return err
}

func (f *fake) MoveCard(_ context.Context, _ provider.Issue, column string) error {
	done, err := f.lock("MoveCard")
	defer done()
	f.moves = append(f.moves, column)
	return err
}

func (f *fake) change(branch string) *provider.Change {
	if !f.changes[branch] {
		return nil
	}
	return &provider.Change{Number: 7, URL: "https://example.com/7", Head: sh(f.origin, "rev-parse", branch)}
}

func (f *fake) FindChange(_ context.Context, _, branch string) (*provider.Change, error) {
	done, err := f.lock("FindChange")
	defer done()
	return f.change(branch), err
}

func (f *fake) MergedHead(context.Context, string, string, string) (string, error) {
	done, err := f.lock("MergedHead")
	defer done()
	return f.merged, err
}

func (f *fake) EnsureChange(_ context.Context, _ provider.Issue, branch, _ string) (provider.Change, error) {
	done, err := f.lock("EnsureChange")
	defer done()
	if err != nil {
		return provider.Change{}, err
	}
	if !f.changes[branch] {
		f.changes[branch] = true
		f.created++
	}
	return *f.change(branch), nil
}

func (f *fake) CI(context.Context, string, provider.Change) (provider.CI, error) {
	done, err := f.lock("CI")
	defer done()
	if err != nil || len(f.ci) == 0 {
		return provider.CI{State: provider.CIPassed}, err
	}
	next := f.ci[0]
	f.ci = f.ci[1:]
	return next, nil
}

// agent is a scripted harness.
type agent struct {
	mu        sync.Mutex
	missing   bool
	prompts   []string
	reviews   []string // verdicts in turn; approved once used up
	implement func(ctx context.Context, dir string) (string, error)
	review    func(dir string)
	commits   int
}

func (a *agent) Name() string { return "fake" }

func (a *agent) Available() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.missing {
		return errors.New("fake not found on PATH")
	}
	return nil
}

func (a *agent) commit(dir string) string {
	a.mu.Lock()
	a.commits++
	name := fmt.Sprintf("file%d", a.commits)
	a.mu.Unlock()
	_ = os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600)
	sh(dir, "add", "-A")
	sh(dir, "commit", "-m", name)
	return `{"status":"done","summary":"added ` + name + `"}`
}

func (a *agent) Run(ctx context.Context, req harness.Request, events chan<- harness.Event) (harness.Result, error) {
	a.mu.Lock()
	a.prompts = append(a.prompts, req.Prompt)
	implement, review := a.implement, a.review
	verdict := `{"approved":true,"findings":"","verification":"ran tests"}`
	if req.ReadOnly && len(a.reviews) > 0 {
		verdict, a.reviews = a.reviews[0], a.reviews[1:]
	}
	a.mu.Unlock()
	events <- harness.Event{Kind: "text", Text: "working"}
	if req.ReadOnly {
		if review != nil {
			review(req.Dir)
		}
		return json.RawMessage(verdict), nil
	}
	if implement == nil {
		return json.RawMessage(a.commit(req.Dir)), nil
	}
	out, err := implement(ctx, req.Dir)
	return json.RawMessage(out), err
}

const rejected = `{"approved":false,"findings":"- broken","verification":"ran tests"}`

type world struct {
	t      *testing.T
	fake   *fake
	agent  *agent
	loop   *Loop
	config protocol.Config

	mu     sync.Mutex
	events []protocol.Event
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, fake: newFake(t), agent: &agent{}, config: protocol.Config{
		TriggerLabel: "jjjunior", MaxRounds: 3, Parallel: 2, Timeout: "1m", Provider: "fake", Scope: "g", Harness: "fake",
	}}
	w.start(&git.Git{Root: t.TempDir()})
	return w
}

// start makes a new loop, as a restarted server would.
func (w *world) start(g *git.Git) {
	w.loop = New(func() protocol.Config {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.config
	}, map[string]provider.Provider{"fake": w.fake}, map[string]harness.Harness{"fake": w.agent}, g, func(e protocol.Event) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.events = append(w.events, e)
	})
	w.loop.CIInterval, w.loop.NoCI = time.Millisecond, 5*time.Millisecond
}

func (w *world) set(change func(*protocol.Config)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	change(&w.config)
}

// tick polls once and waits for what it started.
func (w *world) tick() {
	w.loop.poll(context.Background())
	w.loop.runs.Wait()
}

func (w *world) expect(states ...string) {
	w.t.Helper()
	if got := strings.Join(w.fake.posted(), ","); got != strings.Join(states, ",") {
		w.t.Fatalf("posted %q, want %q\n%s\n%s", got, states, w.output(), w.last())
	}
}

func (w *world) last() string {
	w.fake.mu.Lock()
	defer w.fake.mu.Unlock()
	if c := w.fake.comments[1]; len(c) > 0 {
		return c[len(c)-1].Body
	}
	return ""
}

func (w *world) output() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var b strings.Builder
	for _, e := range w.events {
		fmt.Fprintln(&b, e.Title, e.Status, e.Text)
	}
	return b.String()
}
