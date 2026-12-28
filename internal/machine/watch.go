//go:build linux || darwin

package machine

import (
	"bufio"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/session"
)

const lookEvery = time.Second

// sight is what a watch saw at one look: the sessions of the computer, newest
// first, and its commands that wait for a yes.
type sight struct {
	at        time.Time // before it looked, so that nothing falls between two watches
	sessions  []proto.Record
	approvals []proto.Approval
	overload  *proto.Overload // nil when all is well
	measured  session.Measured
	most      *proto.Record // the session of this computer that takes the most
}

// watch tells what changes for this computer, until it leaves.
func (c *visit) watch(req proto.Request) error {
	lines := signsOfLife(c.in)
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	silent := time.NewTimer(proto.DeadAfter)
	var before *sight
	for {
		now, err := c.look(before)
		if err != nil {
			return err
		}
		told := news(before, now)
		if before == nil && !req.Since.IsZero() {
			told[0].Event.Ended = overSince(now.sessions, req.Since)
		}
		for _, f := range told {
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
func (c *visit) look(before *sight) (*sight, error) {
	at := time.Now().UTC()
	s, err := LoadState()
	if err != nil {
		return nil, err
	}
	if _, known := s.Peers[c.peer]; !known {
		return nil, noAccess()
	}
	all, err := c.own()
	if err != nil {
		return nil, err
	}
	now := &sight{at: at, sessions: all}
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
	c.weigh(before, now)
	return now, nil
}

// weigh says whether the machine has too much to do, and finds the session behind it.
func (c *visit) weigh(before, now *sight) {
	was := ""
	if before != nil && before.overload != nil {
		was = before.overload.Why
	}
	s := procs.Now()
	why := s.Overloaded(was)
	if why == "" {
		return
	}
	now.overload = &proto.Overload{Why: why, Memory: s.Memory, Free: s.Free, Busy: s.Busy}
	// Who has the processors shows only between two looks.
	var then session.Measured
	if why == proto.NoProcessor {
		if then = (session.Measured{}); before != nil && before.measured != nil {
			then = before.measured
		}
	}
	if most, measured, ok := session.Biggest(c.peer, then); ok {
		now.most, now.measured = &most, measured
	}
}

// overSince gives the sessions that ended after a time. When one was lost, nobody knows
// when that was, so all of those are in it.
func overSince(all []proto.Record, since time.Time) []proto.Record {
	var over []proto.Record
	for _, r := range all {
		if !r.Lives() && (r.Ended == nil || !r.Ended.Before(since)) {
			over = append(over, r)
		}
	}
	return over
}

// news is what changed between two looks. Without one before, it is the state.
func news(before, now *sight) []proto.Frame {
	if before == nil {
		e := &proto.Event{Type: proto.EventState, Time: now.at, Sessions: []proto.Record{}, Approvals: append([]proto.Approval{}, now.approvals...)}
		for _, r := range now.sessions {
			if r.Lives() {
				e.Sessions = append(e.Sessions, r)
			}
		}
		if e.Overload = now.overload; e.Overload != nil {
			e.Session = now.most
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
	switch {
	case now.overload != nil && (before.overload == nil || before.overload.Why != now.overload.Why):
		all = append(all, proto.Frame{Event: &proto.Event{Type: proto.EventOverload, Overload: now.overload, Session: now.most}})
	case now.overload == nil && before.overload != nil:
		all = append(all, proto.Frame{Event: &proto.Event{Type: proto.EventRelieved}})
	}
	return all
}
