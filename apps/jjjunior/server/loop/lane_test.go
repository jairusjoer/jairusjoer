package loop

import (
	"testing"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/provider"
)

// comments turns bodies into comments written one minute apart.
func comments(bodies ...string) []provider.Comment {
	var out []provider.Comment
	for i, body := range bodies {
		out = append(out, provider.Comment{Body: body, CreatedAt: time.Unix(int64(i*60), 0)})
	}
	return out
}

func marked(state State, sha string, round int) string {
	return "text\n\n" + Marker{state, sha, round}.String()
}

func TestInfer(t *testing.T) {
	change := &provider.Change{Head: "abc"}
	outOfOrder := comments(marked(NeedsHuman, "", 1), "please retry")
	outOfOrder[0], outOfOrder[1] = outOfOrder[1], outOfOrder[0]

	tests := map[string]struct {
		facts Facts
		want  Decision
	}{
		"closed": {
			Facts{Closed: true, Change: change, Comments: comments(marked(Approved, "abc", 1), "thanks")},
			Decision{Done, RemoveWorktree, 0},
		},
		"new issue": {Facts{}, Decision{ToDo, Implement, 0}},
		"discussion before the first run": {
			Facts{Comments: comments("some context")},
			Decision{ToDo, Implement, 0},
		},
		"change without a review": {Facts{Change: change}, Decision{Review, Verify, 0}},
		"approved": {
			Facts{Change: change, Comments: comments(marked(Approved, "abc", 2))},
			Decision{Review, Wait, 2},
		},
		"needs a human": {
			Facts{Change: change, Comments: comments(marked(NeedsHuman, "abc", 3))},
			Decision{Review, Wait, 3},
		},
		"blocked before there is a change": {
			Facts{Comments: comments(marked(NeedsHuman, "", 1))},
			Decision{Review, Wait, 1},
		},
		"answer to a blocked agent": {
			Facts{Comments: comments(marked(NeedsHuman, "", 1), "use the v2 API")},
			Decision{Rework, Implement, 0},
		},
		"feedback on an approved change": {
			Facts{Change: change, Comments: comments(marked(Approved, "abc", 2), "rename this")},
			Decision{Rework, Implement, 0},
		},
		"feedback listed before the marker it follows": {
			Facts{Comments: outOfOrder},
			Decision{Rework, Implement, 0},
		},
		"rejected": {
			Facts{Change: change, Comments: comments(marked(ChangesRequested, "abc", 1))},
			Decision{Rework, Implement, 1},
		},
		"fix pushed after a rejection": {
			Facts{Change: change, Comments: comments(marked(ChangesRequested, "def", 1))},
			Decision{Review, Verify, 1},
		},
		"rejected and the change is gone": {
			Facts{Comments: comments(marked(ChangesRequested, "abc", 1))},
			Decision{Rework, Implement, 1},
		},
		"quoted marker is feedback": {
			Facts{Comments: comments(marked(Approved, "abc", 1), "> "+Marker{Approved, "abc", 1}.String()+"\nwhy?")},
			Decision{Rework, Implement, 0},
		},
		"round out of range is not a marker": {
			Facts{Comments: comments("<!-- jjjunior state=approved sha=abc round=99999999999999999999 -->")},
			Decision{ToDo, Implement, 0},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Infer(test.facts); got != test.want {
				t.Errorf("got %+v, want %+v", got, test.want)
			}
		})
	}
}
