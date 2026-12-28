package client

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// link is one connection to a gate.
type link struct {
	target Target
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	errors tailBuffer
	met    bool
	spoke  bool // it gave an answer

	// Only with ssh:
	complained chan struct{} // closed when all of errors is there
	used       func()        // tells that the connection works

	// Only for a direct connection:
	wire   *direct.Conn
	done   func()
	failed *proto.Problem
}

func (l *link) read() (proto.Frame, error) {
	var f proto.Frame
	// sshd starts the gate with the shell of the user, whose own settings may
	// print something first.
	for n := 0; !l.met && n < 200; n++ {
		if b, err := l.out.Peek(1); err != nil || b[0] == '{' {
			break
		}
		if _, err := proto.ReadLine(l.out); err != nil {
			return f, err
		}
	}
	l.met = true
	err := proto.ReadJSON(l.out, &f)
	if err == nil && l.used != nil {
		l.used()
		l.used = nil
	}
	if err == nil && !l.spoke {
		l.spoke = true
		saw(l.target.Name)
	}
	if f.Error != nil {
		f.Error.Message = proto.Printable(f.Error.Message)
	}
	return f, err
}

// answered waits for the first byte of the gate. Without one, it closes the link
// and keeps why, so that the caller can still try another address.
func (l *link) answered() bool {
	if _, err := l.out.Peek(1); err == nil {
		return true
	}
	l.failed = l.close()
	return false
}

// neverReached is for a link with ssh that did not answer. It is true only when
// ssh says that it stopped before the machine could get the request.
func (l *link) neverReached() bool {
	why := l.errors.String()
	return slices.ContainsFunc([]string{"ssh: connect to host", "Could not resolve hostname", "Host key verification failed",
		"kex_exchange_identification", "during banner exchange"}, func(sign string) bool { return strings.Contains(why, sign) })
}

// close ends the connection and says why there was none.
func (l *link) close() *proto.Problem {
	if l.spoke { // a long connection can end hours after its first answer
		l.spoke = false
		saw(l.target.Name)
	}
	if l.failed != nil {
		return l.failed
	}
	if l.wire != nil {
		// First the timer: when the network died, a write hangs, and the end of the
		// input waits for it.
		timer := time.AfterFunc(2*time.Second, func() { l.wire.Close() })
		defer timer.Stop()
		l.in.Close()
		io.Copy(io.Discard, l.out)
		l.done()
		return proto.NewProblem(proto.Unreachable, "can't talk to %s: the connection was closed", l.target.Name)
	}
	timer := time.AfterFunc(2*time.Second, func() { l.cmd.Process.Kill() })
	defer timer.Stop()
	l.in.Close()
	io.Copy(io.Discard, l.out)
	l.cmd.Wait()
	select {
	case <-l.complained:
	case <-time.After(200 * time.Millisecond): // a shared connection may still hold it
	}
	why, name := l.errors.String(), l.target.Name
	switch {
	case strings.Contains(why, "Host key verification failed") || strings.Contains(why, "REMOTE HOST IDENTIFICATION"):
		return proto.NewProblem(proto.WrongHost, "can't talk to %s: it has another key than when you paired it. If the machine was not set up again, somebody may be in between", name)
	case strings.Contains(why, "Permission denied"):
		return proto.NewProblem(proto.NoAccess, "can't talk to %s: it doesn't accept this computer any more", name)
	case l.cmd.ProcessState != nil && l.cmd.ProcessState.ExitCode() == 1:
		return proto.NewProblem(proto.NoAccess, "can't talk to %s: it did not answer like hop. Its access may be gone, or hop was moved there", name)
	case why == "":
		why = "the connection was closed"
	}
	return proto.NewProblem(proto.Unreachable, "can't talk to %s: %s", name, why)
}

// Ask sends a request with one answer. Output before it goes to each.
func Ask(ctx context.Context, t Target, req proto.Request, each func(proto.Frame) error) (json.RawMessage, error) {
	l, err := dial(ctx, t, req)
	if err != nil {
		return nil, err
	}
	for {
		f, err := l.read()
		if err != nil {
			why := l.close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, why
		}
		if !f.Last() {
			if each != nil {
				if err := each(f); err != nil {
					l.close()
					return nil, err
				}
			}
			continue
		}
		l.close()
		if f.Error != nil {
			return nil, f.Error
		}
		return f.OK, nil
	}
}

func AskMachine(ctx context.Context, name string, req proto.Request, answer any) error {
	t, err := FindMachine(name)
	if err != nil {
		return err
	}
	b, err := Ask(ctx, t, req, nil)
	if err != nil || answer == nil {
		return err
	}
	return json.Unmarshal(b, answer)
}
