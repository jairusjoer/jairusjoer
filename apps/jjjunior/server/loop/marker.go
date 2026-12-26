package loop

import (
	"fmt"
	"regexp"
	"strconv"
)

// State is the verdict recorded in a marker.
type State string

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
}

func (m Marker) String() string {
	return fmt.Sprintf("<!-- jjjunior state=%s sha=%s round=%d -->", m.State, m.SHA, m.Round)
}

// Anchored to the end, so a human quoting a marker is still a human.
var markerPattern = regexp.MustCompile(`<!-- jjjunior state=([a-z-]+) sha=([0-9a-f]*) round=(\d+) -->\s*$`)

func parseMarker(body string) (Marker, bool) {
	match := markerPattern.FindStringSubmatch(body)
	if match == nil {
		return Marker{}, false
	}
	round, err := strconv.Atoi(match[3])
	if err != nil {
		return Marker{}, false
	}
	return Marker{State: State(match[1]), SHA: match[2], Round: round}, true
}
