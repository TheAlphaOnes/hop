//go:build linux || darwin

package machine

import (
	"fmt"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

const (
	ModeRead    = "read-only"
	ModeSandbox = "sandbox"
	ModeHost    = "host" // like sandbox, and the owner approves what runs outside of it
	ModeFull    = "full" // all that the user of the machine can do, without a question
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

// Limits are what the owner sets. 0 is no limit.
type Limits struct {
	Sessions int `json:"sessions,omitempty"`  // at the same time
	Hours    int `json:"hours,omitempty"`     // for one session
	OutputMB int `json:"output_mb,omitempty"` // for one session
}

func (l Limits) MaxTime() time.Duration { return time.Duration(l.Hours) * time.Hour }

func (l Limits) MaxOutput() int64 { return int64(l.OutputMB) << 20 }

func (l Limits) String() string {
	var all []string
	if l.Sessions > 0 {
		all = append(all, fmt.Sprintf("%d sessions at once", l.Sessions))
	}
	if l.Hours > 0 {
		all = append(all, fmt.Sprintf("%d hours for each", l.Hours))
	}
	if l.OutputMB > 0 {
		all = append(all, fmt.Sprintf("%d MB of output for each", l.OutputMB))
	}
	if len(all) == 0 {
		return "none"
	}
	return strings.Join(all, ", ")
}

func (g Grant) String() string {
	return proto.DescribeRights(g.Mode, g.Network, g.Hosts, g.Logins, g.Read)
}
