package hop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"
)

// Session is a command on a machine. Its methods can be used from different
// goroutines. Wait for its end or Detach, so that hop is gone too.
//
// As with exec.Cmd, output that is not a Pipe never holds anything up, and one that
// is must be read, or the session never comes to its end. With a Pipe for both,
// read them at the same time, or use Next: they are one stream, and nothing is read
// ahead. The command itself does not wait for you.
type Session struct {
	ID string // for Attach
	// Machine runs it, also when a selector such as @linux chose it.
	Machine string
	// Stdin waits while the command does not read. It gives io.ErrClosedPipe
	// when the session is over or has no Pipe for it. Close ends the input.
	Stdin          io.WriteCloser
	Stdout, Stderr io.Reader // with Pipe in Options

	on       *Machine
	hop      *process
	o        Options
	mu       sync.Mutex
	cond     *sync.Cond // on every change of what follows
	piece    *Output    // waits to be taken; the next is read only after that
	position int64
	left     error // why this program left before the end
	over     bool
	end      End
	err      error
}

// Output is a piece of output, and the position after it.
type Output struct {
	Data     []byte
	Stderr   bool  // true for stderr
	Position int64 // after this piece
}

// End tells how a session ended.
type End struct {
	Reason  string // exit, signal, stopped, timeout, output_limit, resource_limit, failed, lost
	Code    int    // exit code, or 128 + signal
	Message string // for people
}

// Success is true for exit code 0.
func (e End) Success() bool { return e.Reason == "exit" && e.Code == 0 }

func (m *Machine) open(ctx context.Context, r request, o Options) (*Session, error) {
	r["machine"] = m.Name
	p, f, err := m.hop.start(ctx, r, func(f frame) bool { return f.Session != "" })
	if err != nil {
		return nil, err
	}
	if !p.release() {
		p.finish(f, nil)
		return nil, ctx.Err()
	}
	// A selector as the name chose a machine, which all that follows is for.
	if f.Machine != "" {
		m = m.hop.Machine(f.Machine)
	}
	from, _ := r["from"].(int64)
	s := &Session{ID: f.Session, Machine: m.Name, on: m, hop: p, o: o, position: from}
	s.cond = sync.NewCond(&s.mu)
	in := &stdin{hop: p, closed: o.Stdin == nil}
	s.Stdin, s.Stdout, s.Stderr = in, reader{s, false}, reader{s, true}
	go s.run()
	if o.Stdin != nil && o.Stdin != Pipe {
		go s.feed()
	}
	return s, nil
}

// run passes the output on until the session is over or left.
func (s *Session) run() {
	f, err := s.hop.read()
	for err == nil && f.End == nil && f.Error == nil && s.show(f) {
		f, err = s.hop.read()
	}
	err = s.hop.finish(f, err)
	s.change(func() {
		if f.End != nil {
			s.end = *f.End
		} else if s.left != nil {
			err = s.left
		}
		s.over, s.err, s.piece = true, err, nil
	})
}

// show waits until the program took the line. It says false when it left.
func (s *Session) show(f frame) bool {
	if s.o.OnLink != nil && (f.Link == "lost" || f.Link == "back") {
		s.o.OnLink(f.Link == "back")
	}
	o, w := &Output{f.Out, false, f.Pos}, s.o.Stdout
	if len(f.Err) > 0 {
		o, w = &Output{f.Err, true, f.Pos}, s.o.Stderr
	}
	if len(o.Data) == 0 {
		return true
	}
	if w != nil && w != Pipe {
		if _, err := w.Write(o.Data); err != nil {
			s.leave(err, grace)
			return false
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.piece = o; w != Pipe {
		s.taken(len(o.Data))
	}
	s.cond.Broadcast()
	for s.piece != nil && s.left == nil {
		s.cond.Wait()
	}
	return s.left == nil
}

func (s *Session) change(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
	s.cond.Broadcast()
}

// until waits, with the lock held. If the session is over first, it says why.
func (s *Session) until(ctx context.Context, ready func() bool) error {
	defer context.AfterFunc(ctx, func() { s.change(func() {}) })()
	for !ready() {
		switch {
		case s.over && s.err != nil:
			return s.err
		case s.over:
			return io.EOF
		case ctx.Err() != nil:
			return ctx.Err()
		}
		s.cond.Wait()
	}
	return nil
}

// taken moves the position only when the program has the whole piece.
func (s *Session) taken(n int) {
	if s.piece.Data = s.piece.Data[n:]; len(s.piece.Data) == 0 {
		s.position, s.piece = s.piece.Position, nil
		s.cond.Broadcast()
	}
}

var errNoPipe = errors.New("hop: this output is not a Pipe in the options")

// Next gives the next piece of the output that is a Pipe, in order, and io.EOF at
// the end. Use it or Stdout and Stderr, not both.
func (s *Session) Next(ctx context.Context) (Output, error) {
	if s.o.Stdout != Pipe && s.o.Stderr != Pipe {
		return Output{}, errNoPipe
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.until(ctx, func() bool { return s.piece != nil }); err != nil {
		return Output{}, err
	}
	o := *s.piece
	s.taken(len(o.Data))
	return o, nil
}

type reader struct {
	s      *Session
	stderr bool
}

func (r reader) Read(b []byte) (int, error) {
	s := r.s
	if r.stderr && s.o.Stderr != Pipe || !r.stderr && s.o.Stdout != Pipe {
		return 0, errNoPipe
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.until(context.Background(), func() bool { return s.piece != nil && s.piece.Stderr == r.stderr })
	if err != nil {
		return 0, err
	}
	n := copy(b, s.piece.Data)
	s.taken(n)
	return n, nil
}

// Position is that after the last piece of output that you got. Save it with ID,
// once you used the output, and Attach goes on there after a restart. A piece of
// which Stdout or Stderr gave only a part comes again as a whole.
func (s *Session) Position() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.position
}

// Wait gives the end, which comes after all output. When the context ends, only
// Wait ends.
func (s *Session) Wait(ctx context.Context) (End, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.until(ctx, func() bool { return s.over }); err != nil {
		return End{}, err
	}
	return s.end, s.err
}

// Signal is what a session can be sent.
type Signal string

// Signals that Signal can send.
const (
	Interrupt Signal = "interrupt"
	Terminate Signal = "terminate"
)

// Signal goes the way of the input, and waits while that waits. Stop does not.
func (s *Session) Signal(sig Signal) error { return s.hop.send(request{"signal": sig}) }

// Stop ends the session, and returns when it is over there. Wait gives its end.
func (s *Session) Stop(ctx context.Context) error { return s.on.Stop(ctx, s.ID) }

// Detach leaves the session, which goes on for its Keep, and returns when hop is
// gone. Everybody who waits gets ErrDetached. After the end it does nothing.
//
// Input that was written just before can be lost, because hop does not tell what
// has arrived. Wait for an answer of the command first.
func (s *Session) Detach() {
	s.leave(ErrDetached, grace)
	s.Wait(context.Background())
}

// abandon leaves the session at once, without waiting for hop to end its ssh.
func (s *Session) abandon() {
	s.leave(ErrDetached, cancelGrace)
	s.Wait(context.Background())
}

func (s *Session) leave(why error, after time.Duration) {
	s.change(func() {
		if !s.over && s.left == nil {
			s.left = why
			s.hop.in.Close()
			time.AfterFunc(after, s.hop.kill)
		}
	})
}

// feed copies the input of the options.
func (s *Session) feed() {
	switch _, err := io.Copy(s.Stdin, s.o.Stdin); err {
	case nil:
		s.Stdin.Close()
	case errNoInput: // Wait says why
	default:
		s.leave(fmt.Errorf("hop: can't read the input: %w", err), grace)
	}
}

// errNoInput is not io.ErrClosedPipe itself, because Options.Stdin can give that.
var errNoInput = fmt.Errorf("hop: the session takes no input: %w", io.ErrClosedPipe)

type stdin struct {
	hop    *process
	mu     sync.Mutex // so that two writes don't mix
	closed bool
}

func (i *stdin) Write(b []byte) (done int, err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		return 0, errNoInput
	}
	for part := range slices.Chunk(b, 256<<10) { // a line has at most 1 MiB
		if err := i.hop.send(request{"in": part}); err != nil {
			return done, err
		}
		done += len(part)
	}
	return done, nil
}

func (i *stdin) Close() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.closed {
		i.closed = true
		i.hop.send(request{"eof": true}) // a command that is gone needs no end
	}
	return nil
}
