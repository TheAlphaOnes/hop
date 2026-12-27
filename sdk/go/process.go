package hop

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	maxLine = 8 << 20
	grace   = 3 * time.Second // for a hop that should end by itself, before it is killed
	// cancelGrace is shorter: a cancelled request has nothing left to drain.
	cancelGrace = 500 * time.Millisecond
)

// request is a line for hop. The first one has an op.
type request map[string]any

// frame is a line from hop. End, OK or Error is in the last one.
type frame struct {
	Session  string
	Out, Err []byte
	Pos      int64
	Link     string
	End      *End
	OK       json.RawMessage
	Error    *Error
	// Of news, or the machine that a selector chose.
	Machine string
	Event   *event
}

func failed(format string, a ...any) *Error {
	return &Error{Code: CodeHopFailed, Message: fmt.Sprintf(format, a...)}
}

// process is one `hop api`. Whoever has one must finish it.
type process struct {
	cmd    *exec.Cmd
	mu     sync.Mutex // one line at a time
	in     io.WriteCloser
	out    io.ReadCloser
	lines  *bufio.Scanner
	stderr tail
	// release unties it from the context, or says false if that is over already.
	release func() bool
}

// start sends a request, and gives the first line that is enough.
func (h *Hop) start(ctx context.Context, r request, enough func(frame) bool) (*process, frame, error) {
	if ctx.Err() != nil {
		return nil, frame{}, ctx.Err()
	}
	if !utf8.ValidString(fmt.Sprint(r["command"], r["env"], r["dir"], r["path"])) { // JSON would change it silently
		return nil, frame{}, &Error{Code: CodeBadRequest, Message: "commands, variables and paths must be UTF-8"}
	}
	args := []string{"api"}
	if h.Home != "" {
		args = []string{"--home", h.Home, "api"}
	}
	p := &process{cmd: exec.Command(cmp.Or(h.Program, "hop"), args...)}
	p.cmd.Stderr, p.cmd.WaitDelay = &p.stderr, grace
	var errIn, errOut error
	p.in, errIn = p.cmd.StdinPipe()
	p.out, errOut = p.cmd.StdoutPipe()
	err := errors.Join(errIn, errOut)
	if err == nil {
		err = p.cmd.Start()
	}
	if err != nil {
		return nil, frame{}, failed("can't start hop: %v. To install it: https://github.com/TheAlphaOnes/hop#install", err)
	}
	p.lines = bufio.NewScanner(p.out)
	p.lines.Buffer(nil, maxLine+1)
	p.release = context.AfterFunc(ctx, func() {
		p.cmd.Process.Signal(syscall.SIGTERM) // hop then also ends its ssh
		time.AfterFunc(cancelGrace, p.kill)
	})
	r["v"] = 1
	p.send(r) // a failure shows when reading
	for {
		f, err := p.read()
		if err == nil && (f.Error == nil || f.Machine != "") {
			if enough(f) {
				return p, f, nil
			}
			continue
		}
		err = p.finish(f, err)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, frame{}, err
	}
}

func (p *process) send(r request) error {
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := p.in.Write(append(line, '\n')); err != nil {
		return errNoInput
	}
	return nil
}

func (p *process) read() (f frame, err error) {
	if !p.lines.Scan() {
		return f, cmp.Or(p.lines.Err(), io.EOF)
	}
	err = json.Unmarshal(p.lines.Bytes(), &f)
	return f, err
}

func (p *process) kill() {
	p.cmd.Process.Kill()
	p.out.Close()
}

// finish waits until hop is gone. It takes what read gave last, and says what
// went wrong.
func (p *process) finish(f frame, err error) error {
	p.release()
	p.in.Close()
	timer := time.AfterFunc(grace, p.kill)
	defer timer.Stop()
	io.Copy(io.Discard, p.out)
	p.cmd.Wait()
	why := strings.TrimSpace(strings.ToValidUTF8(string(p.stderr), "?"))
	switch {
	case err == io.EOF:
		return failed("hop ended without an answer (%v): %s", p.cmd.ProcessState, why)
	case err != nil:
		return failed("hop sent a line that can't be read (%v): %s", err, why)
	case f.Error != nil:
		return f.Error
	}
	return nil
}

// ask is for requests with one answer. Output before it goes to each.
func ask[T any](ctx context.Context, h *Hop, r request, each func(frame)) (answer T, err error) {
	p, f, err := h.start(ctx, r, func(f frame) bool {
		if each != nil {
			each(f)
		}
		return f.OK != nil
	})
	if err != nil {
		return answer, err
	}
	p.finish(f, nil)
	if err := json.Unmarshal(f.OK, &answer); err != nil {
		return answer, failed("hop gave an answer that can't be read: %v", err)
	}
	return answer, nil
}

// tail keeps the end of what hop complains about.
type tail []byte

func (t *tail) Write(b []byte) (int, error) {
	*t = append(*t, b...)
	*t = (*t)[max(0, len(*t)-4<<10):]
	return len(b), nil
}
