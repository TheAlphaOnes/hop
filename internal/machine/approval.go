//go:build linux || darwin

package machine

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/notify"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

func (c *visit) mayUseHost(req proto.Request, dir string) error {
	if c.grant.Mode != ModeHost {
		return proto.NewProblem(proto.Forbidden, "commands outside the sandbox are off; the owner can run `hop mode host` on this machine")
	}
	if len(req.Env) > 0 {
		// A changed PATH would make another command of the approved one.
		return proto.NewProblem(proto.Forbidden, "a command outside the sandbox can't get variables")
	}
	if len(proto.QuoteCommand(req.Command)) > maxHostCommand {
		return proto.NewProblem(proto.BadRequest, "the command is too long to be approved by a person")
	}
	return needApproval(Approval{Peer: c.peer, Command: req.Command, Dir: dir, Input: req.Input, Terminal: req.Terminal != nil})
}

func (a Approval) same(b Approval) bool {
	return a.Peer == b.Peer && slices.Equal(a.Command, b.Command) && a.Dir == b.Dir && a.Input == b.Input && a.Terminal == b.Terminal
}

// needApproval returns nil once for a command that the owner approved.
func needApproval(want Approval) error {
	set, err := LoadSettings()
	if err != nil {
		return err
	}
	var wait error
	asked := "" // only the first time
	err = updateState(func(s *State) error {
		pending := 0
		for id, a := range s.Approvals {
			if time.Now().After(a.Expires) {
				delete(s.Approvals, id)
				continue
			}
			if a.same(want) {
				if a.Denied {
					wait = proto.NewProblem(proto.Forbidden, "the owner refused this command; don't ask for it again")
					return nil
				}
				if a.Approved {
					delete(s.Approvals, id)
					return nil
				}
				wait = approvalError(id)
				return nil
			}
			if a.Peer == want.Peer && !a.Denied {
				pending++
			}
		}
		if pending >= maxPending {
			return proto.NewProblem(proto.OverLimit, "too many commands are waiting for approval")
		}
		id := proto.RandomID()
		want.Expires = time.Now().Add(set.minutes("approval-minutes"))
		s.Approvals[id] = want
		asked = id
		wait = approvalError(id)
		return nil
	})
	if err != nil {
		return err
	}
	if to := set.Get("notify"); asked != "" && to != "" {
		// The agent waits for this, but a person takes longer anyway.
		if err := notify.Send(to, fmt.Sprintf("%s: a command waits for your yes: hop approve %s", set.OwnName(), asked)); err != nil {
			audit.Note(want.Peer, "notify", asked, "failed: "+err.Error())
		}
	}
	return wait
}

// Allow says yes to what the owner has seen, and to nothing that took its place.
func Allow(id string, seen Approval) error {
	return updateState(func(s *State) error {
		now, ok := s.Approvals[id]
		if !ok || now.Denied || !now.same(seen) {
			return errors.New("it is no longer waiting")
		}
		now.Approved = true
		s.Approvals[id] = now
		return nil
	})
}

// Deny keeps the answer until the question would have expired, so that the agent
// hears it when it asks again.
func Deny(id string) error {
	return updateState(func(s *State) error {
		a, ok := s.Approvals[id]
		if !ok || a.Denied || time.Now().After(a.Expires) {
			return errors.New("nothing with this id is waiting")
		}
		a.Denied, a.Approved = true, false
		s.Approvals[id] = a
		return nil
	})
}

func approvalError(id string) error {
	p := proto.NewProblem(proto.ApprovalRequired, "needs approval: the owner must run `hop approve %s` on that machine in the next minutes; then send the same command again", id)
	p.Approval = id
	return p
}
