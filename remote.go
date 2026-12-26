package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

// remoteSession is a session on another machine that looks like one process, also
// when the connection is lost and made again.
type remoteSession struct {
	target target
	req    Request
	show   func(Frame) error // gets the output, in order

	mu      sync.Mutex
	cond    *sync.Cond
	begun   bool   // the machine answered once
	input   []byte // what the machine did not confirm yet
	at      int64  // where input begins
	eof     bool
	eofSent bool
	signals []string
	over    bool

	session string
	pos     int64
	keep    time.Duration
}

func newRemote(t target, req Request, show func(Frame) error) *remoteSession {
	r := &remoteSession{target: t, req: req, show: show}
	r.cond = sync.NewCond(&r.mu)
	if req.Op == "start" && r.req.ID == "" {
		r.req.ID = longID()
	}
	if req.Op == "attach" {
		r.session, r.pos = req.Session, req.From
	}
	return r
}

var errOver = errors.New("the session is over")

// Write waits while too much input is on its way.
func (r *remoteSession) Write(p []byte) (int, error) {
	done := 0
	for len(p) > 0 {
		r.mu.Lock()
		for len(r.input) >= inputWindow && !r.over {
			r.cond.Wait()
		}
		if r.over {
			r.mu.Unlock()
			return done, errOver
		}
		n := min(len(p), inputWindow-len(r.input))
		r.input = append(r.input, p[:n]...)
		r.cond.Broadcast()
		r.mu.Unlock()
		p, done = p[n:], done+n
	}
	return done, nil
}

func (r *remoteSession) closeInput() { r.change(func() { r.eof = true }) }
func (r *remoteSession) signal(name string) {
	r.change(func() { r.signals = append(r.signals, name) })
}

// drain waits until the machine has all input, but not for ever.
func (r *remoteSession) drain(atMost time.Duration) {
	late := false
	timer := time.AfterFunc(atMost, func() { r.change(func() { late = true }) })
	defer timer.Stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	for !late && !r.over && (len(r.input) > 0 || len(r.signals) > 0 || r.eof && !r.eofSent) {
		r.cond.Wait()
	}
}

func (r *remoteSession) change(fn func()) {
	r.mu.Lock()
	fn()
	r.cond.Broadcast()
	r.mu.Unlock()
}

// run stays until the session is over, or until ctx is.
func (r *remoteSession) run(ctx context.Context) (End, error) {
	defer r.change(func() { r.over = true })
	contact, wait, lost, tries := time.Now(), 500*time.Millisecond, false, 0
	for {
		req := r.req
		if r.session != "" {
			req = Request{Op: "attach", Session: r.session, From: r.pos, Watch: r.req.Watch}
		}
		l, err := dial(ctx, r.target, req)
		if err != nil {
			return End{}, err
		}
		met, end, err := r.talk(l, lost)
		why := l.close()
		switch {
		case err != nil:
			return End{}, err
		case end != nil:
			return *end, nil
		case ctx.Err() != nil:
			return End{}, ctx.Err()
		case why.Code != unreachable:
			return End{}, why
		}
		if met {
			contact, wait, lost = time.Now(), 500*time.Millisecond, false
		}
		tries++
		r.mu.Lock()
		begun, keep := r.begun, r.keep
		r.mu.Unlock()
		switch {
		case !begun && (tries > 1 || time.Since(contact) > 5*time.Second || r.req.Op == "start" && r.req.Keep == 0):
			// One that is not kept is gone by now, and asking for it again would
			// run it twice.
			return End{}, why
		case begun && keep == 0:
			return End{}, problem(unreachable, "the connection to %s was lost, so the command was stopped there", r.target.name)
		case begun && time.Since(contact) > keep+time.Minute:
			return End{}, problem(unreachable, "%s did not come back in time (%s)", r.target.name, why.Message)
		}
		if begun && !lost {
			lost = true
			if err := r.show(Frame{Link: "lost"}); err != nil {
				return End{}, err
			}
		}
		select {
		case <-ctx.Done():
			return End{}, ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, 15*time.Second)
	}
}

// talk uses one connection until it is lost or the session is over.
func (r *remoteSession) talk(l *link, again bool) (met bool, end *End, err error) {
	gone := make(chan struct{})
	defer func() { close(gone); r.change(func() {}) }()
	for {
		f, readErr := l.read()
		if readErr != nil {
			return met, nil, nil
		}
		if f.Error != nil {
			return met, nil, f.Error
		}
		if f.Session != "" && !sessionRe.MatchString(f.Session) {
			return met, nil, problem(internalError, "%s gave a session without a good id", r.target.name)
		}
		if f.Session != "" && f.Took != nil && !met {
			met = true
			r.change(func() {
				r.session = f.Session
				if f.Keep > 0 || !r.begun {
					r.keep = time.Duration(f.Keep) * time.Second
				}
				if !r.begun {
					r.begun, r.at = true, *f.Took
				}
				r.confirm(*f.Took)
			})
			go r.sendInput(l, *f.Took, gone)
			hello := Frame{V: protocolVersion, Session: f.Session, Pos: r.pos}
			if again {
				hello = Frame{Link: "back"}
			}
			if err := r.show(hello); err != nil {
				return met, nil, err
			}
			continue
		}
		if f.Took != nil {
			r.change(func() { r.confirm(*f.Took) })
		}
		if len(f.Out) > 0 || len(f.Err) > 0 {
			if err := r.show(f); err != nil {
				return met, nil, err
			}
			r.pos = f.Pos
		}
		if f.End != nil {
			f.End.Message = printable(f.End.Message)
			return met, f.End, nil
		}
	}
}

// confirm forgets input that the machine has. It holds the lock.
func (r *remoteSession) confirm(took int64) {
	if n := took - r.at; n > 0 && n <= int64(len(r.input)) {
		r.input, r.at = r.input[n:], took
		if len(r.input) == 0 {
			r.input = nil
		}
	}
}

func (r *remoteSession) sendInput(l *link, next int64, gone chan struct{}) {
	out := &lines{w: l.in}
	go func() { // so that the machine sees when this computer is gone
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-gone:
				return
			case <-t.C:
				if out.send(struct{}{}) != nil {
					return
				}
			}
		}
	}()
	eofSent := false
	for {
		r.mu.Lock()
		var signals []string
		var piece []byte
		var eof bool
		for {
			select {
			case <-gone:
				r.mu.Unlock()
				return
			default:
			}
			signals, r.signals = r.signals, nil
			rest := r.input[min(max(next-r.at, 0), int64(len(r.input))):]
			piece = append([]byte(nil), rest[:min(len(rest), chunkSize)]...)
			eof = r.eof && len(rest) == len(piece) && !eofSent
			if len(signals) > 0 || len(piece) > 0 || eof {
				break
			}
			r.cond.Wait()
		}
		r.mu.Unlock()
		for _, s := range signals {
			if out.send(InputFrame{Signal: s}) != nil {
				return
			}
		}
		if len(piece) > 0 || eof {
			at := next
			if out.send(InputFrame{In: piece, At: &at, EOF: eof}) != nil {
				return
			}
			next += int64(len(piece))
			if eofSent = eof; eof {
				r.change(func() { r.eofSent = true })
			}
		}
	}
}
