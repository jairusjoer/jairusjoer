package loop

import (
	"context"
	"fmt"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

// step is a part of a run that clients can follow.
type step struct {
	loop  *Loop
	event protocol.Event
}

func (j *job) step(title string) step {
	j.loop.mu.Lock()
	j.loop.steps++
	n := j.loop.steps
	j.loop.mu.Unlock()
	id := j.issue.ID()
	s := step{j.loop, protocol.Event{
		Type: protocol.Step, ID: fmt.Sprintf("%s/%d", id, n), Issue: id, Title: title, Status: protocol.Running,
		Started: time.Now().UnixMilli(),
	}}
	j.loop.Emit(s.event)
	return s
}

func (s step) output(kind, text string) {
	s.loop.Emit(protocol.Event{Type: protocol.Output, Step: s.event.ID, Kind: kind, Text: text})
}

func (s step) end(ctx context.Context, err error) {
	s.event.Status, s.event.Ended = protocol.Done, time.Now().UnixMilli()
	if err != nil {
		kind := "error"
		s.event.Status = protocol.Failed
		if ctx.Err() != nil {
			kind, s.event.Status = "aborted", protocol.Aborted
		}
		s.output(kind, err.Error())
	}
	s.loop.Emit(s.event)
}
