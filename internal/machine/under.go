//go:build linux || darwin

package machine

import (
	"errors"
	"os"
	"slices"

	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/session"
)

// A computer can let another one in, with `hop link`. The new one is under it: here it
// never has more rights than the one that let it in, and has none when that one is gone.

// whoShares finds the computer in whose session this runs.
func whoShares() (string, error) {
	r, err := session.Load(os.Getenv(procs.Variable))
	if err != nil || !r.Lives() {
		return "", errors.New("--link is for `hop link`, which starts this from another computer; without it, `hop share` lets one in by your own right")
	}
	return r.Peer, nil
}

// under gives a computer and all that came in through it.
func (s *State) under(id string) []string {
	all := []string{id}
	for i := 0; i < len(all); i++ {
		for other, p := range s.Peers {
			if p.Under == all[i] && !slices.Contains(all, other) {
				all = append(all, other)
			}
		}
	}
	return all
}

// GrantOf is what a computer may do now.
func (s *State) GrantOf(id string) Grant {
	g, p := s.ownGrant(id), s.Peers[id]
	for range s.Peers { // no more steps than there are computers, also when the file is damaged
		if p.Under == "" {
			return g
		}
		above, known := s.Peers[p.Under]
		if !known {
			break
		}
		g, p = g.within(s.ownGrant(p.Under)), above
	}
	if p.Under != "" {
		return Grant{Mode: ModeRead}
	}
	return g
}

func (s *State) ownGrant(id string) Grant {
	if p, ok := s.Peers[id]; ok && p.Grant != nil {
		return *p.Grant
	}
	return s.Grant
}

// within cuts a grant down to what another one has too.
func (g Grant) within(most Grant) Grant {
	if strength(most.Mode) < strength(g.Mode) {
		g.Mode = most.Mode
	}
	g.Limits = g.Limits.within(most.Limits)
	if most.Mode == ModeFull { // which has all that follows, whatever the lists say
		return g
	}
	switch {
	case most.Network:
	case g.Network:
		g.Network, g.Hosts = false, most.Hosts
	default:
		g.Hosts = both(g.Hosts, most.Hosts)
	}
	g.Read, g.Logins = both(g.Read, most.Read), both(g.Logins, most.Logins)
	return g
}

func (l Limits) within(most Limits) Limits {
	for mine, limit := range map[*int]int{&l.Sessions: most.Sessions, &l.Hours: most.Hours, &l.OutputMB: most.OutputMB, &l.Processes: most.Processes} {
		if limit > 0 && (*mine == 0 || *mine > limit) {
			*mine = limit
		}
	}
	all := procs.Now().Memory // to compare 50% with 4G
	if a, b := l.MaxMemory(all), most.MaxMemory(all); b > 0 && (a == 0 || a > b) {
		l.Memory = most.Memory
	}
	return l
}

func both(a, b []string) []string {
	var all []string
	for _, s := range a {
		if slices.Contains(b, s) {
			all = append(all, s)
		}
	}
	return all
}

// maxDepth is through how many machines work can come. It is against agents that give each
// other work in a circle by accident. With full rights, one could also lie about it.
const maxDepth = 3

func checkDepth(n int) error {
	if n < 0 || n > maxDepth {
		return proto.NewProblem(proto.Forbidden, "this work came through %d machines, and hop stops at %d, so that agents can't give each other work without end", n, maxDepth)
	}
	return nil
}
