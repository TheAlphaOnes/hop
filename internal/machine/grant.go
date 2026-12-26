package machine

import (
	"fmt"
	"slices"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func (g Grant) String() string {
	return proto.DescribeRights(g.Mode, g.Network, g.Hosts, g.Logins, g.Read)
}

// ChangeGrant changes the rights of one computer, or those of all that have
// none of their own. In that case, limit can also take away from the others.
func ChangeGrant(peer string, fn func(*Grant) error, limit ...func(*Grant) error) (Grant, error) {
	var g Grant
	err := updateState(func(s *State) error {
		g = s.Grant
		if peer != "" {
			p, ok := s.Peers[peer]
			if !ok {
				return fmt.Errorf("there is no paired computer %q; see `hop peers`", peer)
			}
			g = s.GrantOf(peer)
			g.Read, g.Hosts, g.Logins = slices.Clone(g.Read), slices.Clone(g.Hosts), slices.Clone(g.Logins)
			if err := fn(&g); err != nil {
				return err
			}
			own := g
			p.Grant = &own
			s.Peers[peer] = p
			return nil
		}
		if err := fn(&g); err != nil {
			return err
		}
		s.Grant = g
		for id, p := range s.Peers {
			for _, fn := range limit {
				if p.Grant == nil {
					continue
				}
				own := *p.Grant
				if err := fn(&own); err != nil {
					return err
				}
				p.Grant = &own
				s.Peers[id] = p
			}
		}
		return nil
	})
	return g, err
}

// Strength orders the modes.
func Strength(mode string) int { return slices.Index([]string{ModeRead, ModeSandbox, ModeHost}, mode) }

const (
	ModeRead    = "read-only"
	ModeSandbox = "sandbox"
	ModeHost    = "host"
)

// Grant is what a computer may do here.
type Grant struct {
	Mode    string   `json:"mode"`
	Network bool     `json:"network"`
	Read    []string `json:"read,omitempty"` // folders with programs, which the sandbox can read
	Limits  Limits   `json:"limits,omitempty"`
	Hosts   []string `json:"hosts,omitempty"`  // that the sandbox can reach without network
	Logins  []string `json:"logins,omitempty"` // agents that may use a key of hop login
}

// Limits that are 0 get a default.
type Limits struct {
	Sessions int `json:"sessions,omitempty"`  // at the same time
	Hours    int `json:"hours,omitempty"`     // for one session
	OutputMB int `json:"output_mb,omitempty"` // for one session
}

func or(n, standard int) int {
	if n > 0 {
		return n
	}
	return standard
}
