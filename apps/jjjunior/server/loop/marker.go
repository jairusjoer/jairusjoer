package loop

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// State is the verdict recorded in a marker.
type State string

// The verdicts.
const (
	Approved         State = "approved"
	ChangesRequested State = "changes-requested"
	NeedsHuman       State = "needs-human"
)

// Marker is the hidden HTML comment ending every jjjunior comment. It is how
// verdicts and the round count survive restarts.
type Marker struct {
	State State
	SHA   string // commit the verdict is about; empty if there is none
	Round int
	// Seen is when the newest human comment the agent was given was written.
	// Anything later is feedback, even if it arrived before this marker.
	Seen time.Time
}

func (m Marker) String() string {
	var seen int64
	if !m.Seen.IsZero() {
		seen = m.Seen.UnixMilli()
	}
	return fmt.Sprintf("<!-- jjjunior state=%s sha=%s round=%d seen=%d -->", m.State, m.SHA, m.Round, seen)
}

// Anchored to the end, so a quoted marker is just text.
var markerPattern = regexp.MustCompile(`<!-- jjjunior state=([a-z-]+) sha=([0-9a-f]*) round=(\d+) seen=(\d+) -->\s*$`)

func parseMarker(body string) (Marker, bool) {
	match := markerPattern.FindStringSubmatch(body)
	if match == nil {
		return Marker{}, false
	}
	round, roundErr := strconv.Atoi(match[3])
	seen, seenErr := strconv.ParseInt(match[4], 10, 64)
	if roundErr != nil || seenErr != nil {
		return Marker{}, false
	}
	m := Marker{State: State(match[1]), SHA: match[2], Round: round}
	if seen > 0 {
		m.Seen = time.UnixMilli(seen)
	}
	return m, true
}

// stripMarker removes the marker from a comment body.
func stripMarker(body string) string { return markerPattern.ReplaceAllString(body, "") }
