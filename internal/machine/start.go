package machine

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/session"
	"github.com/TheAlphaOnes/hop/internal/store"
)

var errRights = errors.New("the rights changed")

// start begins again when the owner changes the rights in the middle, so that
// what runs always has the rights of the moment in which it began.
func (c *visit) start(req proto.Request) error {
	for range 5 {
		if err := c.startOnce(req); !errors.Is(err, errRights) {
			return err
		}
		s, err := LoadState()
		if err != nil {
			return err
		}
		if _, known := s.Peers[c.peer]; !known {
			return proto.NewProblem(proto.NoAccess, "this computer no longer has access")
		}
		c.state, c.grant = s, s.GrantOf(c.peer)
	}
	return proto.NewProblem(proto.Unavailable, "the owner is changing the rights; ask again")
}

func (c *visit) startOnce(req proto.Request) error {
	if req.ID == "" {
		req.ID = proto.LongID()
	} else if !proto.SessionRe.MatchString(req.ID) {
		return proto.NewProblem(proto.BadRequest, "an id has 16 to 64 hex digits")
	}
	if c.grant.Mode != ModeSandbox && c.grant.Mode != ModeHost {
		return proto.NewProblem(proto.Forbidden, "this machine is read-only; its owner can run `hop mode sandbox` on it")
	}
	folder, err := c.folder()
	if err != nil {
		return err
	}
	rec := proto.Record{ID: req.ID, Peer: c.peer}
	if req.Agent != nil {
		if err := c.useAgent(&req, &rec, folder); err != nil {
			return err
		}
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
	case req.Host && len(req.Logins) > 0:
		return proto.NewProblem(proto.Forbidden, "a login is only for the sandbox")
	}
	if err := c.checkLogins(req.Logins); err != nil {
		return err
	}
	if err := sandbox.CheckEnv(req.Env); err != nil {
		return err
	}
	dir := folder
	if req.Host && req.Dir == "" {
		if dir, err = os.UserHomeDir(); err != nil { // agents can't change files there
			return err
		}
	} else if req.Dir != "" {
		if dir, err = subfolder(folder, req.Dir); err != nil {
			return err
		}
	}
	limit := c.grant.Limits.MaxTime()
	timeout := time.Duration(req.Timeout) * time.Second
	if timeout == 0 || timeout > limit {
		timeout = limit
	}
	spec := sandbox.Spec{ID: req.ID, Peer: c.peer, Who: c.who, Command: req.Command, Folder: folder, Dir: dir, Env: req.Env,
		Host: req.Host, Input: req.Input, Network: c.grant.Network, Keep: min(time.Duration(req.Keep)*time.Second, timeout),
		Timeout: timeout, MaxOutput: c.grant.Limits.MaxOutput(), Hosts: c.grant.Hosts, Logins: req.Logins}
	for _, p := range c.grant.Read {
		if r, err := store.RealPath(p); err == nil && checkShared(r, false) == nil {
			spec.Read = append(spec.Read, r)
		}
	}
	rec.Command, rec.Dir, rec.Host, rec.State, rec.Started = req.Command, dir, req.Host, proto.StateStarting, time.Now().UTC()

	// The same start can come twice, when the first answer was lost.
	if old, err := session.Load(req.ID); err == nil && old.Peer == c.peer {
		if !slices.Equal(old.Command, rec.Command) || old.Dir != rec.Dir || old.Host != rec.Host {
			return proto.NewProblem(proto.BadRequest, "this id belongs to another command")
		}
		return session.Attach(req.ID, 0, false, c.in, c.out.W)
	}
	if req.Host {
		if err := c.mayUseHost(req, dir); err != nil {
			return err
		}
	} else if err := sandbox.Prove(); err != nil {
		return proto.NewProblem(proto.Unavailable, "%v", err)
	}
	fresh := false
	err = updateState(func(s *State) error {
		if _, ok := s.Peers[c.peer]; !ok {
			return proto.NewProblem(proto.NoAccess, "this computer no longer has access")
		}
		if !reflect.DeepEqual(s.GrantOf(c.peer), c.grant) {
			return errRights
		}
		fresh, err = session.Make(rec, c.grant.Limits.MaxSessions())
		return err
	})
	if err != nil {
		return err
	}
	if fresh {
		if err := session.Start(spec); err != nil {
			os.RemoveAll(store.SessionPath(req.ID))
			return err
		}
	}
	return session.Attach(req.ID, 0, false, c.in, c.out.W)
}
