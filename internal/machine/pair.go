//go:build linux || darwin

package machine

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

func pair(id string, req proto.Request) error {
	pub, err := keys.CleanPublicKey(req.Key)
	if err != nil {
		return proto.NewProblem(proto.BadRequest, "%v", err)
	}
	name := req.Client
	if !keys.NameRe.MatchString(name) {
		name = "computer"
	}
	peerID := proto.RandomID()
	err = updateState(func(s *State) error {
		expires, ok := s.Pairs[id]
		if !ok {
			return proto.NewProblem(proto.NoAccess, "this code was already used")
		}
		if time.Now().After(expires) {
			return proto.NewProblem(proto.NoAccess, "this code has expired; run `hop share` again")
		}
		p := Peer{Name: name, Added: time.Now().UTC(), Code: id, Under: s.PairUnder[id]}
		if _, known := s.Peers[p.Under]; p.Under != "" && !known {
			return proto.NewProblem(proto.NoAccess, "the computer that made this code has no access any more")
		}
		if mode, own := s.PairModes[id]; own {
			g := s.Grant
			g.Mode, p.Grant = mode, &g
		}
		if _, direct := s.PairKeys[id]; direct {
			p.Key = strings.Fields(pub)[1]
			for _, other := range s.Peers {
				if other.Key == p.Key {
					return proto.NewProblem(proto.BadRequest, "this key is in use already")
				}
			}
		} else {
			line, err := gateLine("peer", peerID, pub, time.Time{})
			if err != nil {
				return err
			}
			if err := editAuthorizedKeys(s.AuthorizedKeys, line, "hop-pair-"+id); err != nil {
				return err
			}
		}
		delete(s.Pairs, id)
		delete(s.PairKeys, id)
		delete(s.PairModes, id)
		delete(s.PairUnder, id)
		s.Peers[peerID] = p
		return nil
	})
	if err != nil {
		return err
	}
	return audit.Note(name+" ("+peerID+")", "pair", "", "paired")
}

// Revoke takes the right away first, also from those that came in through this
// computer. What fails after that can't give it back.
func Revoke(id string) error {
	var gone, lines []string
	keys := ""
	err := updateState(func(s *State) error {
		if _, ok := s.Peers[id]; !ok {
			return noPeer(id)
		}
		gone = s.under(id)
		for _, id := range gone {
			if s.Peers[id].Key == "" { // the others came in directly, so SSH knows nothing about them
				keys, lines = s.AuthorizedKeys, append(lines, "hop-peer-"+id)
			}
			delete(s.Peers, id)
		}
		for k, a := range s.Approvals {
			if slices.Contains(gone, a.Peer) {
				delete(s.Approvals, k)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	var stopped error
	for _, id := range gone {
		stopped = errors.Join(stopped, stopAll(id))
	}
	if keys == "" {
		return stopped
	}
	err = updateState(func(*State) error { return editAuthorizedKeys(keys, "", lines...) })
	return errors.Join(stopped, err)
}

func (c *visit) unpair(proto.Request) error {
	if err := Revoke(c.peer); err != nil {
		return err
	}
	return proto.SendOK(c.out, struct{}{})
}
