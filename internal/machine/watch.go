package machine

import (
	"bufio"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/session"
)

const lookEvery = time.Second

// sight is what a watch saw at one look: the sessions of the computer, newest
// first, and its commands that wait for a yes.
type sight struct {
	sessions  []proto.Record
	approvals []proto.Approval
}

// watch tells what changes for this computer, until it leaves.
func (c *visit) watch(proto.Request) error {
	lines := signsOfLife(c.in)
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	silent := time.NewTimer(proto.DeadAfter)
	var before *sight
	for {
		now, err := c.look()
		if err != nil {
			return err
		}
		for _, f := range news(before, now) {
			if c.out.Send(f) != nil {
				return nil // the client is gone
			}
		}
		before = now
		for waiting := true; waiting; {
			select {
			case <-tick.C:
				waiting = false
			case _, open := <-lines:
				if !open {
					return nil
				}
				silent.Reset(proto.DeadAfter)
			case <-silent.C:
				return nil
			}
		}
	}
}

// signsOfLife gets a value for each line of the client, and is closed when its
// input ends.
func signsOfLife(in *bufio.Reader) <-chan struct{} {
	lines := make(chan struct{})
	go func() {
		defer close(lines)
		for {
			if _, err := proto.ReadLine(in); err != nil {
				return
			}
			lines <- struct{}{}
		}
	}()
	return lines
}

// look reads the state again each time, so that a revoke ends the watch.
func (c *visit) look() (*sight, error) {
	s, err := LoadState()
	if err != nil {
		return nil, err
	}
	if _, known := s.Peers[c.peer]; !known {
		return nil, noAccess()
	}
	all, err := session.All(c.peer)
	if err != nil {
		return nil, err
	}
	now := &sight{sessions: slices.DeleteFunc(all, func(r proto.Record) bool { return r.Aside })}
	for id, a := range s.Approvals {
		if a.Peer == c.peer && !a.Approved && !a.Denied && time.Now().Before(a.Expires) {
			now.approvals = append(now.approvals, proto.Approval{ID: id, Command: a.Command, Expires: a.Expires})
		}
	}
	slices.SortFunc(now.approvals, func(a, b proto.Approval) int {
		if c := a.Expires.Compare(b.Expires); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return now, nil
}

// news is what changed between two looks. Without one before, it is the state.
func news(before, now *sight) []proto.Frame {
	if before == nil {
		e := &proto.Event{Type: proto.EventState, Sessions: []proto.Record{}, Approvals: append([]proto.Approval{}, now.approvals...)}
		for _, r := range now.sessions {
			if r.Lives() {
				e.Sessions = append(e.Sessions, r)
			}
		}
		return []proto.Frame{{V: proto.Version, Event: e}}
	}
	var all []proto.Frame
	session := func(kind string, r proto.Record) {
		all = append(all, proto.Frame{Event: &proto.Event{Type: kind, Session: &r}})
	}
	approval := func(kind string, a proto.Approval) {
		all = append(all, proto.Frame{Event: &proto.Event{Type: kind, Approval: &a}})
	}

	gone := map[string]proto.Record{}
	for _, r := range before.sessions {
		gone[r.ID] = r
	}
	for _, r := range slices.Backward(now.sessions) { // the oldest first
		old, known := gone[r.ID]
		delete(gone, r.ID)
		if !known {
			session(proto.EventStarted, r)
		}
		if !r.Lives() && (!known || old.Lives()) {
			session(proto.EventEnded, r)
		}
	}
	// One that was not to be kept is forgotten at once, with how it ended.
	for _, r := range slices.Backward(before.sessions) {
		if _, forgotten := gone[r.ID]; forgotten && r.Lives() {
			r.State = proto.StateEnded
			session(proto.EventEnded, r)
		}
	}

	waits := func(in []proto.Approval, id string) bool {
		return slices.ContainsFunc(in, func(a proto.Approval) bool { return a.ID == id })
	}
	for _, a := range now.approvals {
		if !waits(before.approvals, a.ID) {
			approval(proto.EventApproval, a)
		}
	}
	for _, a := range before.approvals {
		if !waits(now.approvals, a.ID) {
			approval(proto.EventAnswered, a)
		}
	}
	return all
}
