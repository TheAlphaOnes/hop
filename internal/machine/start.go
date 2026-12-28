//go:build linux || darwin

package machine

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/session"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// seconds of a request, but not more than a time can hold.
func seconds(n int) time.Duration { return time.Duration(min(n, math.MaxInt32)) * time.Second }

var errRights = errors.New("the rights changed")

// useTerminal checks what the client says about its terminal. Without a command,
// the machine chooses the shell.
func useTerminal(req *proto.Request, full bool) error {
	switch t := req.Terminal; {
	case !t.Valid():
		return proto.NewProblem(proto.BadRequest, "a terminal has 1 to 1000 columns and rows")
	case !proto.TermRe.MatchString(t.Name):
		return proto.NewProblem(proto.BadRequest, "bad name of a terminal %q", t.Name)
	case req.Agent != nil:
		return proto.NewProblem(proto.BadRequest, "an agent has no terminal")
	}
	req.Input = true
	switch {
	case len(req.Command) > 0:
	case full || req.Host:
		req.Command = sandbox.LoginShell()
	default:
		req.Command = sandbox.Shell()
	}
	return nil
}

// start begins again when the owner changes the rights in the middle, so that
// what runs always has the rights of the moment in which it began.
func (c *visit) start(req proto.Request) error {
	if req.ID == "" {
		req.ID = proto.LongID()
	}
	for range 5 {
		err := c.begin(req, "")
		if err == nil {
			return session.Attach(req.ID, 0, false, c.in, c.out.W)
		}
		if !errors.Is(err, errRights) {
			return err
		}
		s, err := LoadState()
		if err != nil {
			return err
		}
		if _, known := s.Peers[c.peer]; !known {
			return noAccess()
		}
		c.state, c.grant = s, s.GrantOf(c.peer)
	}
	return proto.NewProblem(proto.Unavailable, "the owner is changing the rights; ask again")
}

// begin starts what was asked for, unless the session is there already. After a restart
// of the machine, it takes the place of the one that was lost.
func (c *visit) begin(req proto.Request, lost string) error {
	asked := req
	req = goOn(req, lost)
	if !proto.SessionRe.MatchString(req.ID) {
		return proto.NewProblem(proto.BadRequest, "an id has 16 to 64 hex digits")
	}
	if err := checkDepth(req.Depth); err != nil {
		return err
	}
	if c.grant.Mode == ModeRead {
		return proto.NewProblem(proto.Forbidden, "this machine is read-only; its owner can run `hop mode sandbox` on it, or `hop mode full` on a server that is all for agents")
	}
	full := c.grant.Mode == ModeFull
	home := req.Host && req.Dir == ""
	folder, err := c.folder()
	if err != nil {
		return err
	}
	rec := proto.Record{ID: req.ID, Peer: c.peer, Replaces: lost}
	if req.Terminal != nil {
		if err := useTerminal(&req, full); err != nil {
			return err
		}
	}
	if req.Agent != nil {
		if err := c.useAgent(&req, &rec, folder); err != nil {
			return err
		}
		rec.Task = asked.Agent.Task
	}
	if len(req.Command) == 0 || req.Command[0] == "" {
		return proto.NewProblem(proto.BadRequest, "there is no command")
	}
	size := 0
	for _, a := range req.Command {
		size += len(a) + 1
		if strings.ContainsRune(a, 0) {
			return proto.NewProblem(proto.BadRequest, "the command has a zero byte in it")
		}
	}
	switch {
	case size > maxCommand:
		return proto.NewProblem(proto.BadRequest, "the command is too long")
	case strings.HasPrefix(req.Command[0], "-"):
		// The program that makes the sandbox could take it for an option.
		return proto.NewProblem(proto.BadRequest, "a command can't begin with a dash")
	case req.Keep < 0 || req.Timeout < 0:
		return proto.NewProblem(proto.BadRequest, "a time can't be negative")
	case req.Host && !full && len(req.Logins) > 0:
		return proto.NewProblem(proto.Forbidden, "a login is only for the sandbox")
	}
	if err := c.checkLogins(req.Logins); err != nil {
		return err
	}
	if err := c.findAgent(req); err != nil {
		return err
	}
	if err := c.useBrowser(&req); err != nil {
		return err
	}
	if req.Agent != nil && req.Agent.Machines && !full {
		return proto.NewProblem(proto.Unavailable, "an agent can work on other machines only with full rights, because the sandbox hides the keys for them")
	}
	if err := sandbox.CheckEnv(req.Env); err != nil {
		return err
	}
	dir := folder
	if home {
		if dir, err = os.UserHomeDir(); err != nil { // agents can't change files there
			return err
		}
	} else if req.Dir != "" {
		within := folder
		if full && filepath.IsAbs(req.Dir) {
			within = "/"
		}
		if dir, err = subfolder(within, req.Dir); err != nil {
			return err
		}
	}
	req.Host = req.Host || full
	timeout, keep := seconds(req.Timeout), seconds(req.Keep)
	if limit := c.grant.Limits.MaxTime(); limit > 0 && (timeout == 0 || timeout > limit) {
		timeout = limit
	}
	spec := sandbox.Spec{ID: req.ID, Peer: c.peer, Who: c.who, Command: req.Command, Folder: folder, Dir: dir, Env: req.Env,
		Host: req.Host, Full: full, Input: req.Input, Network: c.grant.Network, Keep: keep,
		Aside: req.Aside, Terminal: req.Terminal, Timeout: timeout, MaxOutput: c.grant.Limits.MaxOutput(),
		MaxMemory: c.grant.Limits.MaxMemory(procs.Now().Memory), Swap: c.grant.Limits.Memory == "", MaxProcesses: c.grant.Limits.Processes, Hosts: c.grant.Hosts, Logins: req.Logins, Depth: req.Depth + 1}
	for _, p := range c.grant.Read {
		if r, err := store.RealPath(p); err == nil && checkShared(r, false) == nil {
			spec.Read = append(spec.Read, r)
		}
	}
	rec.Command, rec.Dir, rec.Host, rec.State, rec.Started = req.Command, dir, req.Host, proto.StateStarting, time.Now().UTC()
	rec.Terminal, rec.Aside = req.Terminal != nil, req.Aside

	// The same start can come twice, when the first answer was lost.
	if old, err := session.Load(req.ID); err == nil && old.Peer == c.peer {
		if !slices.Equal(old.Command, rec.Command) || old.Dir != rec.Dir || old.Host != rec.Host || old.Terminal != rec.Terminal {
			return proto.NewProblem(proto.BadRequest, "this id belongs to another command")
		}
		return nil
	}
	if err := c.checkRestart(asked); err != nil {
		return err
	}
	switch {
	case full:
	case req.Host:
		if err := c.mayUseHost(req, dir); err != nil {
			return err
		}
	default:
		if err := sandbox.Prove(); err != nil {
			return proto.NewProblem(proto.Unavailable, "%v. Its owner can also run `hop mode full` there, to let agents work without a sandbox", err)
		}
		if req.Terminal != nil && sandbox.Kind() == sandbox.Builtin {
			return proto.NewProblem(proto.Unavailable, "the built-in sandbox of this machine has no terminals; its owner can install bubblewrap there")
		}
	}
	set, err := LoadSettings()
	if err != nil {
		return err
	}
	spec.Machine, spec.Notify, spec.NotifyAfter = set.OwnName(), set.Get("notify"), seconds(set.number("notify-after"))
	fresh := false
	err = updateState(func(s *State) error {
		if _, ok := s.Peers[c.peer]; !ok {
			return noAccess()
		}
		if !reflect.DeepEqual(s.GrantOf(c.peer), c.grant) {
			return errRights
		}
		fresh, err = session.Make(rec, c.grant.Limits.Sessions)
		return err
	})
	if err != nil {
		return err
	}
	if !fresh {
		return nil
	}
	if req.Restart {
		err = session.SaveRequest(req.ID, asked)
	}
	if err == nil {
		err = session.Start(spec)
	}
	if err != nil {
		os.RemoveAll(store.SessionPath(req.ID))
	}
	return err
}
