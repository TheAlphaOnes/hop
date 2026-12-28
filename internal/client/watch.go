package client

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// rereadEvery is how often a watch of all machines looks for new and removed ones.
const rereadEvery = 5 * time.Second

// News is a line of a watch about one machine: an event, a change of the link or
// an error that ends the news of it.
type News = proto.Frame

// Watch tells what happens on machines, or on all of them when none is named,
// until ctx is over. show is called from one goroutine at a time, and its error
// ends the watch. With named machines, it also ends when none can be watched any
// more, with the last error.
func Watch(ctx context.Context, machines []string, show func(News) error) error {
	for _, name := range machines {
		if _, err := FindMachine(name); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithCancelCause(ctx)
	w := &watcher{show: show, stop: cancel}
	defer w.all.Wait()
	defer cancel(nil)
	if len(machines) > 0 {
		for _, name := range slices.Compact(slices.Sorted(slices.Values(machines))) {
			w.all.Go(func() { w.machine(ctx, name) })
		}
		w.all.Wait()
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return w.last
	}
	w.every = true
	return w.everyMachine(ctx)
}

type watcher struct {
	mu   sync.Mutex // one news at a time
	show func(News) error
	stop context.CancelCauseFunc
	last error // that ended a machine
	// every is a watch of all machines, which drops those that are removed.
	every bool
	all   sync.WaitGroup
}

// everyMachine follows the list of machines.
func (w *watcher) everyMachine(ctx context.Context) error {
	running := map[string]context.CancelFunc{}
	for {
		list, err := MachineList()
		if err != nil {
			return err
		}
		there := map[string]bool{}
		for _, m := range list {
			there[m.Name] = true
			if running[m.Name] == nil {
				own, leave := context.WithCancel(ctx)
				running[m.Name] = leave
				w.all.Go(func() { w.machine(own, m.Name) })
			}
		}
		for name, leave := range running {
			if !there[name] {
				leave()
				delete(running, name)
			}
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(rereadEvery):
		}
	}
}

// tell shows one news, unless nobody wants those of this machine any more.
func (w *watcher) tell(ctx context.Context, n News) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if err := w.show(n); err != nil {
		w.stop(err)
	}
}

// machine watches one until ctx is over, or an error that waiting does not cure.
func (w *watcher) machine(ctx context.Context, name string) {
	wait, begun, lost, fresh, seen := firstWait, false, false, false, &memory{}
	for ctx.Err() == nil {
		err := w.connection(ctx, name, fresh, seen, func() {
			begun = true
			if lost {
				w.tell(ctx, News{Machine: name, Link: "back"})
			}
			wait, lost = firstWait, false
		})
		if ctx.Err() != nil {
			return
		}
		p := proto.AsProblem(err)
		if w.every && p.Code == proto.NotFound {
			return // it was removed just now
		}
		if !mayPass(p) && !(begun && onTheWay(name, p)) {
			w.tell(ctx, News{Machine: name, Error: p})
			w.mu.Lock()
			w.last = p
			w.mu.Unlock()
			return
		}
		if !lost {
			lost = true
			w.tell(ctx, News{Machine: name, Link: "lost"})
		}
		fresh = true
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, longestWait)
	}
}

// mayPass says whether it can be better later.
func mayPass(p *proto.Problem) bool {
	switch p.Code {
	case proto.Unreachable, proto.InternalError, proto.OverLimit:
		return true
	}
	return false
}

// onTheWay says whether only another computer answered, and the machine may still do
// so at another of its addresses. That computer was told nothing.
func onTheWay(name string, p *proto.Problem) bool {
	t, err := FindMachine(name)
	return err == nil && len(t.Also) > 0 && p.Code == proto.WrongHost
}

// connection passes on the news of one connection, until it is over. It calls met
// when the first state is there.
func (w *watcher) connection(ctx context.Context, name string, fresh bool, seen *memory, met func()) error {
	t, err := FindMachine(name)
	if err != nil {
		return err
	}
	t.fresh = fresh
	l, err := dial(ctx, t, proto.Request{Op: "watch", Since: seen.at})
	if err != nil {
		return err
	}
	gone := make(chan struct{})
	defer close(gone)
	go showLife(&proto.Lines{W: l.in}, gone)
	known := false
	for {
		f, err := l.read()
		if err != nil {
			return l.close()
		}
		if f.Error != nil {
			l.close()
			if f.Error.Code == proto.BadRequest && f.Error.Message == "unknown request" {
				f.Error.Message = tooOld(name).Error() // an older hop does not know the request
			}
			return f.Error
		}
		e := trusted(f.Event)
		if e == nil || !known && e.Type != proto.EventState {
			continue
		}
		if !known {
			known = true
			met()
		}
		for _, e := range seen.take(e) {
			w.tell(ctx, News{Machine: name, Event: e})
		}
	}
}

// memory is what a watch knows of a machine, so that after a lost connection it can tell
// what ended in between.
type memory struct {
	at    time.Time               // of the last state, by the clock of the machine
	lives map[string]proto.Record // what was not over yet
	told  map[string]bool         // whose end was told since that state
}

// take gives the news to tell for one event: itself, and after a state what was missed.
func (m *memory) take(e *proto.Event) []*proto.Event {
	switch e.Type {
	case proto.EventStarted:
		m.lives[e.Session.ID] = *e.Session
	case proto.EventEnded:
		delete(m.lives, e.Session.ID)
		m.told[e.Session.ID] = true
	case proto.EventState:
		return m.state(e)
	}
	return []*proto.Event{e}
}

func (m *memory) state(e *proto.Event) []*proto.Event {
	lived, told, since, over := m.lives, m.told, m.at, e.Ended
	m.at, m.lives, m.told, e.Ended = e.Time, map[string]proto.Record{}, map[string]bool{}, nil
	all := []*proto.Event{e}
	for _, r := range e.Sessions {
		m.lives[r.ID] = r
		delete(lived, r.ID)
	}
	if since.IsZero() && lived == nil {
		return all // the first one: all before it is no news
	}
	tell := func(kind string, r proto.Record) { all = append(all, &proto.Event{Type: kind, Session: &r}) }
	for _, r := range slices.Backward(over) { // the oldest first
		_, known := lived[r.ID]
		// Of those that were lost, the machine sends old ones too.
		if m.lives[r.ID].ID != "" || told[r.ID] || !known && r.Ended == nil && !r.Started.After(since) {
			continue
		}
		if !known {
			tell(proto.EventStarted, r)
		}
		tell(proto.EventEnded, r)
		m.told[r.ID] = true
		delete(lived, r.ID)
	}
	// The machine forgot these, or is too old to say how they ended.
	for _, r := range slices.SortedFunc(maps.Values(lived), func(a, b proto.Record) int { return a.Started.Compare(b.Started) }) {
		r.State = proto.StateEnded
		tell(proto.EventEnded, r)
	}
	return all
}

// trusted gives what of an event can be passed on, or nil: a machine may lie.
func trusted(e *proto.Event) *proto.Event {
	if e == nil {
		return nil
	}
	record := func(r *proto.Record) bool {
		if r == nil || !proto.SessionRe.MatchString(r.ID) {
			return false
		}
		if r.End != nil {
			r.End.Message = proto.Printable(r.End.Message)
		}
		return true
	}
	approval := func(a proto.Approval) bool { return proto.ApprovalRe.MatchString(a.ID) }
	switch e.Type {
	case proto.EventState:
		state := &proto.Event{Type: e.Type, Time: e.Time, Sessions: []proto.Record{}, Approvals: []proto.Approval{}}
		for _, r := range e.Sessions {
			if record(&r) {
				state.Sessions = append(state.Sessions, r)
			}
		}
		for _, r := range e.Ended {
			if record(&r) && !r.Lives() {
				state.Ended = append(state.Ended, r)
			}
		}
		for _, a := range e.Approvals {
			if approval(a) {
				state.Approvals = append(state.Approvals, a)
			}
		}
		if state.Overload = e.Overload; e.Overload != nil && record(e.Session) {
			state.Session = e.Session
		}
		return state
	case proto.EventStarted, proto.EventEnded:
		if record(e.Session) {
			return &proto.Event{Type: e.Type, Session: e.Session}
		}
	case proto.EventOverload:
		if e.Overload != nil {
			told := &proto.Event{Type: e.Type, Overload: e.Overload}
			if record(e.Session) {
				told.Session = e.Session
			}
			return told
		}
	case proto.EventRelieved:
		return &proto.Event{Type: e.Type}
	case proto.EventApproval, proto.EventAnswered:
		if e.Approval != nil && approval(*e.Approval) {
			return &proto.Event{Type: e.Type, Approval: e.Approval}
		}
	}
	return nil
}
