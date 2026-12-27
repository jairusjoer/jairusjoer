// Package loop decides what to do with each issue and does it.
package loop

import (
	"slices"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/provider"
)

// Lane is where an issue stands.
type Lane string

// The lanes.
const (
	ToDo   Lane = "to do"
	Rework Lane = "rework"
	Review Lane = "review"
	Done   Lane = "done"
)

// Action is what the server does about it.
type Action string

// The actions.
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
	Lane     Lane
	Action   Action
	Round    int       // review rounds used; 0 again after human feedback
	Reviewed string    // commit of the last review
	Seen     time.Time // newest human comment
}

// Infer derives the lane from facts alone. The first matching rule wins.
func Infer(facts Facts) Decision {
	comments := slices.Clone(facts.Comments)
	// Issue and review comments arrive as separate lists.
	slices.SortStableFunc(comments, func(a, b provider.Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })

	var last, review *Marker
	var seen time.Time
	for _, comment := range comments {
		// Only jjjunior's own account can write a marker; anybody else's is text.
		if marker, ok := parseMarker(comment.Body); ok && comment.Own {
			last = &marker
			if marker.State == Approved || marker.State == ChangesRequested {
				review = &marker
			}
		} else {
			seen = comment.CreatedAt
		}
	}
	// Marker times are in milliseconds, so compare at that precision.
	feedback := last != nil && seen.Truncate(time.Millisecond).After(last.Seen)

	d := Decision{Seen: seen}
	if last != nil && !feedback {
		d.Round = last.Round
	}
	if review != nil {
		d.Reviewed = review.SHA
	}

	switch {
	case facts.Closed:
		d.Lane, d.Action = Done, RemoveWorktree
	case feedback:
		d.Lane, d.Action = Rework, Implement
	case last != nil && (last.State == Approved || last.State == NeedsHuman):
		d.Lane, d.Action = Review, Wait
	// Without a marker nothing says which comments the implementer got before the
	// run was cut off, so it gets them again.
	case facts.Change != nil && last == nil && !seen.IsZero():
		d.Lane, d.Action = Rework, Implement
	case facts.Change != nil && (review == nil || review.SHA != facts.Change.Head):
		d.Lane, d.Action = Review, Verify
	case review != nil && review.State == ChangesRequested:
		d.Lane, d.Action = Rework, Implement
	default:
		d.Lane, d.Action = ToDo, Implement
	}
	return d
}
