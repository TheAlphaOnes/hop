//go:build linux || darwin

package machine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/session"
)

const (
	maxFile        = 4 << 20
	maxCommand     = 128 << 10
	maxHostCommand = 8 << 10 // a person has to read it
	maxPending     = 10      // for each computer
)

// RunGate answers one request. sshd starts it, and tells with the key of the
// connection who is asking.
func RunGate(pairID, peerID string, stdin io.Reader, stdout io.Writer) {
	in, out := bufio.NewReaderSize(stdin, 64<<10), &proto.Lines{W: stdout}
	if err := gate(pairID, peerID, in, out); err != nil {
		out.Send(proto.Frame{Error: proto.AsProblem(err)})
	}
}

func gate(pairID, peerID string, in *bufio.Reader, out *proto.Lines) error {
	timer := time.AfterFunc(30*time.Second, func() { os.Exit(1) }) // nobody says anything
	line, err := proto.ReadLine(in)
	timer.Stop()
	if err != nil {
		return proto.NewProblem(proto.BadRequest, "this key only works with hop")
	}
	var req proto.Request
	if err := json.Unmarshal(line, &req); err != nil {
		return proto.NewProblem(proto.BadRequest, "this key only works with hop")
	}
	if req.V != proto.Version {
		p := proto.NewProblem(proto.WrongVersion, "hop on this machine (%s) speaks another version of the protocol; update hop on both computers", proto.Hop)
		p.Supported = []int{proto.Version}
		return p
	}
	if pairID != "" {
		if req.Op != "pair" {
			return proto.NewProblem(proto.Forbidden, "this code can only be used to pair")
		}
		if err := pair(pairID, req); err != nil {
			return err
		}
		return proto.SendOK(out, struct{}{})
	}

	s, err := LoadState()
	if err != nil {
		return err
	}
	peer, known := s.Peers[peerID]
	if !known {
		return noAccess()
	}
	c := &visit{state: s, peer: peerID, grant: s.GrantOf(peerID), who: peer.Name + " (" + peerID + ")", in: in, out: out}
	handler, known := c.handlers()[req.Op]
	if !known {
		return proto.NewProblem(proto.BadRequest, "unknown request")
	}
	// No record, no action. The keeper notes how a session ended.
	if err := audit.Note(c.who, req.Op, describe(req), "asked"); err != nil {
		return fmt.Errorf("can't write the log, so nothing was done: %w", err)
	}
	if err := handler(req); err != nil {
		audit.Note(c.who, req.Op, describe(req), "refused or failed: "+err.Error())
		return err
	}
	return nil
}

func (c *visit) handlers() map[string]func(proto.Request) error {
	return map[string]func(proto.Request) error{
		"unpair": c.unpair, "info": c.info, "list": c.files, "read": c.files, "write": c.files,
		"start": c.start, "attach": c.attach, "sessions": c.sessions, "logs": c.logs, "stop": c.stop, "connect": c.connect, "ports": c.ports, "watch": c.watch,
	}
}

// can tells a client what this gate knows, whatever the rights are: each op, and
// what a start can have.
func (c *visit) can() []string {
	all := append(slices.Collect(maps.Keys(c.handlers())), "agent", "browser", "chat", "machines", "restart", "terminal")
	slices.Sort(all)
	return all
}

func noAccess() error {
	return proto.NewProblem(proto.NoAccess, "this machine doesn't accept this computer any more")
}

func describe(req proto.Request) string {
	switch req.Op {
	case "start":
		d := proto.QuoteCommand(req.Command)
		if req.Agent != nil {
			d = fmt.Sprintf("%s: %q", req.Agent.Name, req.Agent.Task)
		}
		if req.Terminal != nil && len(req.Command) == 0 {
			d = "the shell"
		}
		if len(req.Logins) > 0 {
			d += " [logins: " + strings.Join(req.Logins, " ") + "]"
		}
		if req.Terminal != nil {
			d = "[terminal] " + d
		}
		if req.Restart {
			d = "[restart] " + d
		}
		if req.Host {
			d = "[host] " + d
		}
		if len(req.Env) > 0 { // never the values
			names := make([]string, 0, len(req.Env))
			for n := range req.Env {
				names = append(names, n)
			}
			slices.Sort(names)
			d += " [variables: " + strings.Join(names, " ") + "]"
		}
		return d
	case "connect":
		return fmt.Sprintf("port %d", req.Port)
	case "attach", "logs", "stop":
		return req.Session
	}
	return req.Path
}

// StopAll ends the sessions of one computer and of those under it, or of all if
// peer is empty.
func StopAll(peer string) error {
	if peer == "" {
		return stopAll("")
	}
	s, err := LoadState()
	if err != nil {
		return err
	}
	for _, id := range s.under(peer) {
		err = errors.Join(err, stopAll(id))
	}
	return err
}

func stopAll(peer string) error {
	all, err := session.All(peer)
	for _, r := range all {
		if r.Lives() {
			err = errors.Join(err, session.Stop(r.ID))
		}
	}
	return err
}

// visit is one request of a paired computer.
type visit struct {
	state *State
	peer  string
	who   string
	grant Grant
	in    *bufio.Reader
	out   *proto.Lines
}

// mine gives a session of this computer. Those of others don't exist for it.
func (c *visit) mine(id string) (proto.Record, error) {
	r, err := session.Load(id)
	if err == nil && r.Peer != c.peer {
		err = proto.NewProblem(proto.NotFound, "there is no session %q", id)
	}
	return r, err
}

func (c *visit) attach(req proto.Request) error {
	if _, err := c.mine(req.Session); err != nil {
		return err
	}
	from := req.From
	if req.Tail > 0 {
		var err error
		if from, err = session.LastOutput(req.Session, req.Tail); err != nil {
			return err
		}
	}
	return session.Attach(req.Session, from, req.Watch, c.in, c.out.W)
}

// own gives the sessions of this computer that somebody started, and not the steps of
// hop itself, such as sending files.
func (c *visit) own() ([]proto.Record, error) {
	all, err := session.All(c.peer)
	return slices.DeleteFunc(all, func(r proto.Record) bool { return r.Aside }), err
}

func (c *visit) sessions(proto.Request) error {
	all, err := c.own()
	if err != nil {
		return err
	}
	if all == nil {
		all = []proto.Record{}
	}
	session.Measure(all)
	return proto.SendOK(c.out, map[string]any{"sessions": all})
}

// logs gives the output so far, and takes the session from nobody.
func (c *visit) logs(req proto.Request) error {
	r, err := c.mine(req.Session)
	if err != nil {
		return err
	}
	pos, err := session.SendOutput(r.ID, req.From, req.Max, c.out.Send)
	if err != nil {
		return err
	}
	return proto.SendOK(c.out, map[string]any{"session": r, "pos": pos})
}

func (c *visit) stop(req proto.Request) error {
	if _, err := c.mine(req.Session); err != nil {
		return err
	}
	if err := session.Stop(req.Session); err != nil {
		return err
	}
	return proto.SendOK(c.out, struct{}{})
}
