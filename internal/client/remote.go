package client

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// The waits between two tries to reach a machine: doubling from one to the other.
const (
	firstWait   = 500 * time.Millisecond
	longestWait = 15 * time.Second
)

// showLife sends a sign of life until gone is closed, so that the machine sees
// when this computer is gone.
func showLife(out *proto.Lines, gone <-chan struct{}) {
	t := time.NewTicker(proto.PingEvery)
	defer t.Stop()
	for {
		select {
		case <-gone:
			return
		case <-t.C:
			if out.Send(struct{}{}) != nil {
				return
			}
		}
	}
}

// remoteSession is a session on another machine that looks like one process, also
// when the connection is lost and made again.
type remoteSession struct {
	target Target
	req    proto.Request
	show   func(proto.Frame) error // gets the output, in order

	mu      sync.Mutex
	cond    *sync.Cond
	begun   bool   // the machine answered once
	input   []byte // what the machine did not confirm yet
	at      int64  // where input begins
	eof     bool
	eofSent bool
	signals []string
	size    proto.Size // of the terminal; a new connection tells it again
	over    bool

	Session string
	Pos     int64
	keep    time.Duration
}

func NewRemote(t Target, req proto.Request, show func(proto.Frame) error) *remoteSession {
	r := &remoteSession{target: t, req: req, show: show}
	r.cond = sync.NewCond(&r.mu)
	if req.Op == "start" && r.req.ID == "" {
		r.req.ID = proto.LongID()
	}
	if req.Op == "start" { // 0 when nobody started this from another computer
		r.req.Depth, _ = strconv.Atoi(os.Getenv(proto.DepthVariable))
	}
	if req.Terminal != nil {
		r.size = req.Terminal.Size
	}
	if req.Op == "attach" {
		r.Session, r.Pos = req.Session, req.From
	}
	return r
}

var (
	errOver       = errors.New("the session is over")
	errNoTerminal = errors.New("the session has no terminal")
)

// Write waits while too much input is on its way.
func (r *remoteSession) Write(p []byte) (int, error) {
	done := 0
	for len(p) > 0 {
		r.mu.Lock()
		for len(r.input) >= proto.InputWindow && !r.over {
			r.cond.Wait()
		}
		if r.over {
			r.mu.Unlock()
			return done, errOver
		}
		n := min(len(p), proto.InputWindow-len(r.input))
		r.input = append(r.input, p[:n]...)
		r.cond.Broadcast()
		r.mu.Unlock()
		p, done = p[n:], done+n
	}
	return done, nil
}

func (r *remoteSession) CloseInput() { r.change(func() { r.eof = true }) }

func (r *remoteSession) Signal(name string) {
	r.change(func() { r.signals = append(r.signals, name) })
}

// Resize tells the machine the new size of the terminal.
func (r *remoteSession) Resize(s proto.Size) { r.change(func() { r.size = s }) }

// Drain waits until the machine has all input, but not for ever.
func (r *remoteSession) Drain(atMost time.Duration) {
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

// Run stays until the session is over, or until ctx is.
func (r *remoteSession) Run(ctx context.Context) (proto.End, error) {
	defer r.change(func() { r.over = true })
	if err := r.checkCan(ctx); err != nil {
		return proto.End{}, err
	}
	contact, wait, lost, tries := time.Now(), firstWait, false, 0
	for {
		req := r.req
		if r.Session != "" {
			req = proto.Request{Op: "attach", Session: r.Session, From: r.Pos, Watch: r.req.Watch}
			if r.Pos == 0 {
				req.Tail = r.req.Tail
			}
		}
		l, err := dial(ctx, r.target, req)
		if err != nil {
			return proto.End{}, err
		}
		met, end, err := r.talk(l, lost)
		why := l.close()
		switch {
		case errors.Is(err, errNoTerminal):
			return proto.End{}, r.noTerminal()
		case r.oldShell(err):
			return proto.End{}, tooOld(r.target.Name)
		case err != nil:
			return proto.End{}, err
		case end != nil:
			return *end, nil
		case ctx.Err() != nil:
			return proto.End{}, ctx.Err()
		case why.Code == proto.WrongHost && r.begun && len(r.target.Also) > 0:
			// On the way, another computer can have one of its addresses. Nothing
			// is sent to it, and the machine may answer at another one soon.
		case why.Code != proto.Unreachable:
			return proto.End{}, why
		}
		if met {
			contact, wait, lost = time.Now(), firstWait, false
		}
		tries++
		r.target.fresh = true
		r.mu.Lock()
		begun, keep := r.begun, r.keep
		r.mu.Unlock()
		switch {
		case !begun && (tries > 1 || time.Since(contact) > 5*time.Second || r.req.Op == "start" && r.req.Keep == 0):
			// One that is not kept is gone by now, and asking for it again would
			// Run it twice.
			return proto.End{}, why
		case begun && keep == 0:
			return proto.End{}, proto.NewProblem(proto.Unreachable, "the connection to %s was lost, so the command was stopped there", r.target.Name)
		case begun && time.Since(contact) > keep+time.Minute:
			return proto.End{}, proto.NewProblem(proto.Unreachable, "%s did not come back in time (%s)", r.target.Name, why.Message)
		}
		if begun && !lost {
			lost = true
			if err := r.show(proto.Frame{Link: "lost"}); err != nil {
				return proto.End{}, err
			}
		}
		select {
		case <-ctx.Done():
			return proto.End{}, ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, longestWait)
	}
}

// checkCan asks first, because an older machine would leave out what it does not know,
// such as the browser of an agent, and say nothing.
func (r *remoteSession) checkCan(ctx context.Context) error {
	if r.req.Op != "start" {
		return nil
	}
	a := r.req.Agent
	if a == nil {
		a = &proto.Agent{}
	}
	var needed []string
	for name, wanted := range map[string]bool{"browser": a.Browser, "machines": a.Machines, "chat": a.Chat != "", "restart": r.req.Restart} {
		if wanted {
			needed = append(needed, name)
		}
	}
	if len(needed) == 0 {
		return nil
	}
	b, err := Ask(ctx, r.target, proto.Request{Op: "info", Quick: true}, nil)
	if err != nil {
		return err
	}
	var i proto.Info
	if err := json.Unmarshal(b, &i); err != nil {
		return err
	}
	for _, n := range needed {
		if !slices.Contains(i.Can, n) {
			return tooOld(r.target.Name)
		}
	}
	return nil
}

// noTerminal is for a session that was to have a terminal and has none. A new
// one means that the machine is too old for it, so it must not run on.
func (r *remoteSession) noTerminal() error {
	if r.req.Op != "start" {
		return proto.NewProblem(proto.BadRequest, "session %s has no terminal; watch it with `hop logs -f %s %s`", r.Session, r.target.Name, r.Session)
	}
	if err := r.Stop(); err != nil {
		return err
	}
	return tooOld(r.target.Name)
}

// oldShell is how an older machine says no to a start without a command.
func (r *remoteSession) oldShell(err error) bool {
	if err == nil || r.req.Terminal == nil || len(r.req.Command) > 0 {
		return false
	}
	p := proto.AsProblem(err)
	return p.Code == proto.BadRequest && p.Message == "there is no command"
}

// Stop ends the session after Run, when nobody wants it any more. Without it, the
// machine would keep the session for a client that comes back.
func (r *remoteSession) Stop() error {
	if r.Session == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := Ask(ctx, r.target, proto.Request{Op: "stop", Session: r.Session}, nil)
	return err
}

// talk uses one connection until it is lost or the session is over.
func (r *remoteSession) talk(l *link, again bool) (met bool, end *proto.End, err error) {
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
		if f.Session != "" && !proto.SessionRe.MatchString(f.Session) {
			return met, nil, proto.NewProblem(proto.InternalError, "%s gave a session without a good id", r.target.Name)
		}
		if f.Session != "" && f.Took != nil && !met {
			met = true
			r.change(func() {
				r.Session = f.Session
				if f.Keep > 0 || !r.begun {
					r.keep = time.Duration(f.Keep) * time.Second
				}
				if !r.begun {
					r.begun, r.at = true, *f.Took
				}
				r.confirm(*f.Took)
			})
			if r.req.Terminal != nil && !f.Terminal {
				return met, nil, errNoTerminal
			}
			go r.sendInput(l, *f.Took, gone)
			hello := proto.Frame{V: proto.Version, Session: f.Session, Pos: r.Pos, Terminal: f.Terminal}
			if again {
				hello = proto.Frame{Link: "back"}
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
			r.Pos = f.Pos
		}
		if f.End != nil {
			f.End.Message = proto.Printable(f.End.Message)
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
	out := &proto.Lines{W: l.in}
	go showLife(out, gone)
	eofSent := false
	var sent proto.Size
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
			piece = append([]byte(nil), rest[:min(len(rest), proto.ChunkSize)]...)
			eof = r.eof && len(rest) == len(piece) && !eofSent
			if len(signals) > 0 || len(piece) > 0 || eof || r.size != sent {
				break
			}
			r.cond.Wait()
		}
		size := r.size
		r.mu.Unlock()
		if size != sent {
			if out.Send(proto.InputFrame{Size: &size}) != nil {
				return
			}
			sent = size
		}
		for _, s := range signals {
			if out.Send(proto.InputFrame{Signal: s}) != nil {
				return
			}
		}
		if len(piece) > 0 || eof {
			at := next
			if out.Send(proto.InputFrame{In: piece, At: &at, EOF: eof}) != nil {
				return
			}
			next += int64(len(piece))
			if eofSent = eof; eof {
				r.change(func() { r.eofSent = true })
			}
		}
	}
}
