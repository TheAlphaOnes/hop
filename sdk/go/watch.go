package hop

import (
	"context"
	"iter"
	"time"
)

// News is one thing that Watch tells about a machine. Type says which of the
// other fields are set.
type News struct {
	Machine string
	// Type is state, started, ended, approval, answered, overloaded, relieved, link or error.
	Type      string
	Sessions  []SessionInfo // state: those that live
	Approvals []Approval    // state: what waits for the owner
	Session   *SessionInfo  // started, ended; overloaded: yours that takes the most, or nil
	Overload  *Overload     // overloaded, and state if it is so
	Approval  *Approval     // approval, answered
	Link      string        // link: lost, back
	// Err is of type error: waiting does not help, and nothing more comes from
	// this machine.
	Err *Error
}

// Overload says what a machine has too little of.
type Overload struct {
	Why          string  // memory or processor
	Memory, Free int64   // bytes
	Busy         float64 // as in Info
}

// Approval is a command that waits for the owner of the machine, who runs
// `hop approve <ID>` there.
type Approval struct {
	ID      string
	Command []string
	Expires time.Time
}

// Watch tells what starts, ends and waits for a yes on the machines, or on all of
// them when none is named. State comes first, and again after a lost connection.
// It goes on until the loop is left or the context ends. It gives an error when
// hop can't go on, and then no more. Types of a newer hop are left out.
func (h *Hop) Watch(ctx context.Context, machines ...string) iter.Seq2[News, error] {
	return func(yield func(News, error) bool) {
		p, f, err := h.start(ctx, request{"op": "watch", "machines": machines}, func(f frame) bool {
			return f.Machine != "" || f.OK != nil
		})
		if err != nil {
			yield(News{}, err)
			return
		}
		defer p.kill() // also when the loop panics; after finish it does nothing
		// A line of one machine does not end it, not even with an error.
		for err == nil && f.OK == nil && (f.Error == nil || f.Machine != "") {
			if n, known := f.news(); known && !yield(n, nil) {
				p.finish(frame{}, nil)
				return
			}
			f, err = p.read()
		}
		err = p.finish(f, err)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			yield(News{}, err)
		}
	}
}

func (f frame) news() (News, bool) {
	n := News{Machine: f.Machine}
	switch {
	case f.Error != nil:
		n.Type, n.Err = "error", f.Error
	case f.Link == "lost" || f.Link == "back":
		n.Type, n.Link = "link", f.Link
	case f.Event == nil:
		return n, false
	default:
		e := f.Event
		n.Type, n.Sessions, n.Approvals, n.Session, n.Approval, n.Overload = e.Type, e.Sessions, e.Approvals, e.Session, e.Approval, e.Overload
		switch e.Type {
		case "state", "relieved":
		case "overloaded":
			return n, e.Overload != nil
		case "started", "ended":
			return n, e.Session != nil
		case "approval", "answered":
			return n, e.Approval != nil
		default:
			return n, false
		}
	}
	return n, true
}

// event is the news of a machine in a line.
type event struct {
	Type      string
	Sessions  []SessionInfo
	Approvals []Approval
	Session   *SessionInfo
	Approval  *Approval
	Overload  *Overload
}
