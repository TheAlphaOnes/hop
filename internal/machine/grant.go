package machine

import (
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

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

func (l Limits) MaxSessions() int { return or(l.Sessions, 16) }

func (l Limits) MaxTime() time.Duration { return time.Duration(or(l.Hours, 24)) * time.Hour }

func (l Limits) MaxOutput() int64 { return int64(or(l.OutputMB, 256)) << 20 }

func (g Grant) String() string {
	return proto.DescribeRights(g.Mode, g.Network, g.Hosts, g.Logins, g.Read)
}
