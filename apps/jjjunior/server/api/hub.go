// Package api serves the server's state to clients over HTTP.
package api

import (
	"slices"
	"sync"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

// What the hub keeps for clients that connect later.
const (
	maxSteps  = 100
	maxOutput = 1000 // events per step
)

type history struct {
	step   protocol.Event
	output []protocol.Event
}

// Hub collects events and hands them to subscribers.
type Hub struct {
	mu          sync.Mutex
	server      []protocol.Event // output without a step
	steps       []*history
	subscribers map[chan protocol.Event]bool
}

// NewHub returns an empty hub.
func NewHub() *Hub { return &Hub{subscribers: map[chan protocol.Event]bool{}} }

func keep(events []protocol.Event, e protocol.Event) []protocol.Event {
	events = append(events, e)
	return slices.Delete(events, 0, max(0, len(events)-maxOutput))
}

// Publish records an event and sends it on. A subscriber that cannot keep up
// is dropped; it gets the history again when it reconnects.
func (h *Hub) Publish(e protocol.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := slices.IndexFunc(h.steps, func(s *history) bool { return s.step.ID == e.ID || s.step.ID == e.Step })
	switch {
	case e.Type == protocol.Step && i < 0:
		h.steps = append(h.steps, &history{step: e})
		if len(h.steps) > maxSteps {
			if old := slices.IndexFunc(h.steps, func(s *history) bool { return s.step.Status != protocol.Running }); old >= 0 {
				h.steps = slices.Delete(h.steps, old, old+1)
			}
		}
	case e.Type == protocol.Step:
		h.steps[i].step = e
	case e.Step != "" && i >= 0:
		h.steps[i].output = keep(h.steps[i].output, e)
	default:
		h.server = keep(h.server, e)
	}
	for c := range h.subscribers {
		select {
		case c <- e:
		default:
			delete(h.subscribers, c)
			close(c)
		}
	}
}

// Subscribe returns the history, a channel of what follows and a function to
// stop.
func (h *Hub) Subscribe() (backlog []protocol.Event, events <-chan protocol.Event, stop func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	backlog = slices.Clone(h.server)
	for _, s := range h.steps {
		backlog = append(append(backlog, s.step), s.output...)
	}
	c := make(chan protocol.Event, 1024)
	h.subscribers[c] = true
	return backlog, c, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.subscribers, c)
	}
}
