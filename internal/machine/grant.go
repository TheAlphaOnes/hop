//go:build linux || darwin

package machine

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"strconv"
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

	Memory    string `json:"memory,omitempty"`    // for one session: 4G, 50% or off. Empty is standardMemory
	Processes int    `json:"processes,omitempty"` // for one session
}

// standardMemory leaves the machine enough to stay reachable. No work that ends well is
// near it, because the system itself needs some too.
const standardMemory = "90%"

var memoryRe = regexp.MustCompile(`^([1-9][0-9]{0,6})([MG%])$`)

// CheckMemory reads what the owner wrote as a limit.
func CheckMemory(s string) error {
	m := memoryRe.FindStringSubmatch(s)
	if s == "off" || m != nil && (m[2] != "%" || len(m[1]) < 3) {
		return nil
	}
	return errors.New("use an amount of memory such as 4G, 800M or 50%, or off")
}

// MaxMemory is in bytes, on a machine with so much memory. 0 is no limit.
func (l Limits) MaxMemory(all int64) int64 {
	m := memoryRe.FindStringSubmatch(cmp.Or(l.Memory, standardMemory))
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	switch m[2] {
	case "M":
		return n << 20
	case "G":
		return n << 30
	}
	return all / 100 * n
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
	if l.Processes > 0 {
		all = append(all, fmt.Sprintf("%d processes for each", l.Processes))
	}
	if m := cmp.Or(l.Memory, standardMemory); m != "off" {
		all = append(all, m+" memory for each")
	}
	if len(all) == 0 {
		return "none"
	}
	return strings.Join(all, ", ")
}

func (g Grant) String() string {
	return proto.DescribeRights(g.Mode, g.Network, g.Hosts, g.Logins, g.Read)
}
