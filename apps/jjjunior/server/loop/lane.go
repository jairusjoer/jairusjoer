// Package loop decides what to do with each issue and does it.
package loop

import (
	"slices"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/provider"
)

// Lane is where an issue stands.
type Lane string

const (
	ToDo   Lane = "to do"
	Rework Lane = "rework"
	Review Lane = "review"
	Done   Lane = "done"
)

// Action is what the server does about it.
type Action string

const (
	Implement      Action = "implement"
	Verify         Action = "verify" // wait for CI, then review
	Wait           Action = "wait"   // for the human
	RemoveWorktree Action = "remove-worktree"
)

// Facts is everything observable about an issue.
type Facts struct {
	Closed   bool
	Change   *provider.Change // nil if there is none
	Comments []provider.Comment
}

// Decision is the lane of an issue and what follows from it.
type Decision struct {
	Lane   Lane
	Action Action
	Round  int // review rounds used; 0 again after human feedback
}

// Infer derives the lane from facts alone. The first matching rule wins.
func Infer(facts Facts) Decision {
	comments := slices.Clone(facts.Comments)
	// Issue and review comments arrive as two lists.
	slices.SortStableFunc(comments, func(a, b provider.Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })

	var last, review *Marker
	var feedback bool // a human wrote after the last marker
	for _, comment := range comments {
		marker, ok := parseMarker(comment.Body)
		if !ok {
			feedback = last != nil
			continue
		}
		last, feedback = &marker, false
		if marker.State == Approved || marker.State == ChangesRequested {
			review = &marker
		}
	}

	var round int
	if last != nil && !feedback {
		round = last.Round
	}
	decide := func(lane Lane, action Action) Decision { return Decision{lane, action, round} }

	switch {
	case facts.Closed:
		return decide(Done, RemoveWorktree)
	case feedback:
		return decide(Rework, Implement)
	case last != nil && (last.State == Approved || last.State == NeedsHuman):
		return decide(Review, Wait)
	case facts.Change != nil && (review == nil || review.SHA != facts.Change.Head):
		return decide(Review, Verify)
	case review != nil && review.State == ChangesRequested:
		return decide(Rework, Implement)
	default:
		return decide(ToDo, Implement)
	}
}
