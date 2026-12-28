//go:build linux || darwin

package machine

import (
	"errors"
	"fmt"
	"slices"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
)

// Change is what the owner wants to be different. What is nil stays as it is.
type Change struct {
	Mode                      *string
	Network                   *Network
	Sessions, Hours, OutputMB *int
	Processes                 *int
	Memory                    *string
}

// Network is what a sandbox can reach: all, some hosts, or nothing.
type Network struct {
	All   bool
	Hosts []string
}

// ParseNetwork reads "all", "off" or a list of hosts.
func ParseNetwork(words []string) (Network, error) {
	var n Network
	if words[0] == "all" || words[0] == "off" {
		if len(words) > 1 {
			return n, fmt.Errorf("%q stands alone", words[0])
		}
		n.All = words[0] == "all"
		return n, nil
	}
	for _, w := range words {
		h, err := sandbox.CleanHost(w)
		if err != nil {
			return n, err
		}
		n.Hosts = with(n.Hosts, h)
	}
	return n, nil
}

func (n Network) off() bool { return !n.All && len(n.Hosts) == 0 }

// setNetwork says whether something was taken away.
func (g *Grant) setNetwork(n Network) (less bool) {
	gone := slices.ContainsFunc(g.Hosts, func(h string) bool { return !slices.Contains(n.Hosts, h) })
	less = !n.All && (g.Network || gone)
	g.Network, g.Hosts = n.All, n.Hosts
	return less
}

// strength orders the modes.
func strength(mode string) int {
	return slices.Index([]string{ModeRead, ModeSandbox, ModeHost, ModeFull}, mode)
}

// ChangeRights changes the rights of one computer, or those of all if peer is
// empty. It says whether rights were taken away: then what runs has to stop.
// Without a change it only looks, so that the computer gets no rights of its own.
func ChangeRights(peer string, c Change) (g Grant, less bool, err error) {
	if c == (Change{}) {
		g, err = rightsOf(peer)
		return g, false, err
	}
	if c.Memory != nil {
		if err := CheckMemory(*c.Memory); err != nil {
			return g, false, err
		}
	}
	if c.Mode != nil {
		if err := checkMode(*c.Mode); err != nil {
			return g, false, err
		}
		if peer == "" {
			if err := updateState(func(s *State) error { s.ModeChosen = true; return nil }); err != nil {
				return g, false, err
			}
		}
		less = *c.Mode == ModeRead // also when it was so: something may still run from before
	}
	g, err = changeGrant(peer, func(g *Grant) error {
		if c.Mode != nil {
			less = less || strength(*c.Mode) < strength(g.Mode)
			g.Mode = *c.Mode
		}
		if c.Network != nil {
			less = g.setNetwork(*c.Network) || less
		}
		for to, n := range map[*int]*int{&g.Limits.Sessions: c.Sessions, &g.Limits.Hours: c.Hours, &g.Limits.OutputMB: c.OutputMB, &g.Limits.Processes: c.Processes} {
			if n != nil {
				*to = *n
			}
		}
		if c.Memory != nil {
			g.Limits.Memory = *c.Memory
		}
		return nil
	}, func(g *Grant) { // to take away means from everybody
		if c.Mode != nil && strength(*c.Mode) < strength(g.Mode) {
			g.Mode, less = *c.Mode, true
		}
		if c.Network != nil && c.Network.off() {
			less = g.setNetwork(Network{}) || less
		}
	})
	return g, less, err
}

// checkMode says why this machine can't have a mode. Host and full work without a
// sandbox: with host, start then refuses all that nobody approved.
func checkMode(mode string) error {
	if strength(mode) < 0 {
		return fmt.Errorf("there is no mode %q; use read-only, sandbox, host or full", mode)
	}
	if mode == ModeSandbox {
		return sandbox.Prove()
	}
	return nil
}

func rightsOf(peer string) (Grant, error) {
	s, err := LoadState()
	if err != nil {
		return Grant{}, err
	}
	if peer == "" {
		return s.Grant, nil
	}
	if _, ok := s.Peers[peer]; !ok {
		return Grant{}, noPeer(peer)
	}
	return s.GrantOf(peer), nil
}

func noPeer(id string) error {
	return fmt.Errorf("there is no paired computer %q; see `hop peers`", id)
}

// AllowFolders lets the sandbox read folders with programs.
func AllowFolders(peer string, folders []string) error {
	_, err := changeGrant(peer, func(g *Grant) error {
		g.Read = with(g.Read, folders...)
		return nil
	}, nil)
	return err
}

// DisallowFolder takes one of them back.
func DisallowFolder(peer, folder string) error {
	_, err := changeGrant(peer, func(g *Grant) error {
		if !slices.Contains(g.Read, folder) {
			return errors.New("the sandbox can't read this folder; see `hop mode`")
		}
		g.Read = without(g.Read, folder)
		return nil
	}, nil)
	return err
}

// AddLogin keeps a key for an agent, and lets the sandbox start that agent.
func AddLogin(peer, agent string, login agents.Login, folders []string) error {
	if err := agents.UpdateLogins(func(all map[string]agents.Login) { all[agent] = login }); err != nil {
		return err
	}
	_, err := changeGrant(peer, func(g *Grant) error {
		g.Logins, g.Read = with(g.Logins, agent), with(g.Read, folders...)
		return nil
	}, nil)
	return err
}

// DropLogin also takes the right to it from everybody, so that a new login is
// not for all of them again.
func DropLogin(agent string) error {
	if err := agents.UpdateLogins(func(all map[string]agents.Login) { delete(all, agent) }); err != nil {
		return err
	}
	drop := func(g *Grant) { g.Logins = without(g.Logins, agent) }
	_, err := changeGrant("", func(g *Grant) error { drop(g); return nil }, drop)
	return err
}

// changeGrant changes the grant of one computer, or the one for all. In that
// case, others changes what computers with a grant of their own have.
func changeGrant(peer string, change func(*Grant) error, others func(*Grant)) (Grant, error) {
	var g Grant
	err := updateState(func(s *State) error {
		if peer == "" {
			if err := change(&s.Grant); err != nil {
				return err
			}
			g = s.Grant
			for _, p := range s.Peers {
				if p.Grant != nil && others != nil {
					others(p.Grant)
				}
			}
			return nil
		}
		p, ok := s.Peers[peer]
		if !ok {
			return noPeer(peer)
		}
		g = s.GrantOf(peer)
		if err := change(&g); err != nil {
			return err
		}
		p.Grant = &g
		s.Peers[peer] = p
		g = s.GrantOf(peer) // one that is under another gets no more than that
		return nil
	})
	return g, err
}

// with adds what is not there yet. Like without, it leaves the first list as it
// was, because two grants can share one.
func with(list []string, more ...string) []string {
	list = slices.Clone(list)
	for _, m := range more {
		if !slices.Contains(list, m) {
			list = append(list, m)
		}
	}
	return list
}

func without(list []string, one string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == one })
}
