package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/internal/testenv"
)

// route answers a call containing match with reply, or with the error that
// reply starts with.
type route struct{ match, reply string }

// stub is a CLI that answers from routes; the first match wins.
func stub(t *testing.T, calls *[]string, routes ...route) api {
	return func(_ context.Context, body any, args ...string) ([]byte, error) {
		call := strings.Join(args, " ")
		if body != nil {
			data, _ := json.Marshal(body)
			call += " " + string(data)
		}
		if calls != nil {
			*calls = append(*calls, call)
		}
		for _, r := range routes {
			if strings.Contains(call, r.match) {
				if message, failed := strings.CutPrefix(r.reply, "error:"); failed {
					return nil, errors.New(message)
				}
				return []byte(r.reply), nil
			}
		}
		t.Errorf("unexpected call %s", call)
		return nil, errors.New("unexpected")
	}
}

func TestAccessExpires(t *testing.T) {
	var cache accessCache
	asked, may := 0, true
	ask := func() (bool, error) { asked++; return may, nil }
	check := func(want bool, calls int) {
		t.Helper()
		if got, err := cache.mayWrite("r", "p", ask); err != nil || got != want || asked != calls {
			t.Fatal(got, err, asked)
		}
	}
	check(true, 1)
	check(true, 1)
	may = false
	cache.until["r\x00p"] = time.Now().Add(-time.Second)
	check(false, 2)
	check(false, 3)
}

func TestIssue(t *testing.T) {
	i := Issue{Repo: "g/p", Number: 2, Assignees: []string{"Me"}, Labels: []string{"JJ"}}
	if i.ID() != "g/p#2" || !i.Eligible("me", "jj") || i.Eligible("you", "jj") || i.Eligible("me", "x") {
		t.Fatal(i)
	}
	i.Closed = true
	if i.Eligible("me", "jj") {
		t.Fatal("closed")
	}
	for name, p := range All() {
		if p == nil {
			t.Fatal(name)
		}
	}
}

func TestMain(m *testing.M) {
	testenv.Main()
	os.Exit(m.Run())
}

func TestCLI(t *testing.T) {
	dir := t.TempDir()
	testenv.Install(t, dir, "glab", "echo \"$@\"; cat\n")
	out, err := cli("glab")(context.Background(), map[string]int{"a": 1}, "x")
	if err != nil || !strings.Contains(string(out), "api x --input -") || !strings.Contains(string(out), `{"a":1}`) {
		t.Fatal(string(out), err)
	}
	if _, err := cli("glab")(context.Background(), func() {}); err == nil {
		t.Fatal("marshalled a func")
	}
}

func TestHelpers(t *testing.T) {
	ctx := context.Background()
	a := stub(t, nil, route{"broken", "error:down"}, route{"junk", "nope"}, route{"pages", "[1][2,3]"},
		route{"graphql", `{"errors":[{"message":"denied"}]}`})
	got, err := list[int](ctx, a, "pages")
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	var n int
	for _, path := range []string{"broken", "junk"} {
		if _, err := list[int](ctx, a, path); err == nil {
			t.Error(path)
		}
		if err := a.get(ctx, path, &n); err == nil {
			t.Error(path)
		}
	}
	if err := a.send(ctx, "POST", "broken", nil, nil); err == nil {
		t.Error("send")
	}
	if err := a.graphql(ctx, &n, "q"); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Error(err)
	}
	if err := stub(t, nil, route{"", "nope"}).graphql(ctx, &n, "q"); err == nil {
		t.Error("junk graphql")
	}
	if err := stub(t, nil, route{"", "error:x"}).graphql(ctx, &n, "q"); err == nil {
		t.Error("failed graphql")
	}

	esc := string(rune(27))
	log := esc + "[32m2026-01-01T10:00:00.1Z 00O hi" + esc + "[0m\nsection_start:12:x\r\n" + strings.Repeat("line\n", 200)
	tail := logTail("job", "url", log)
	if strings.Count(tail, "line") != 150 || strings.Contains(tail, "section") {
		t.Fatal(tail)
	}
	if long := logTail("j", "u", strings.Repeat("x", 30_000)); len(long) > 21_000 {
		t.Fatal(len(long))
	}
	if short := logTail("j", "u", esc+"[32m2026-01-01T10:00:00.1Z hi"); !strings.Contains(short, "\nhi\n") {
		t.Fatal(short)
	}
}
