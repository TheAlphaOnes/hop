package proto

import (
	"fmt"
	"regexp"
	"time"
)

// Event is one piece of news of a watch: state, started, ended, approval or
// answered, overloaded or relieved. The first one is the state.
type Event struct {
	Type      string     `json:"type"`
	Sessions  []Record   `json:"sessions,omitzero"`  // with state: those that live, newest first
	Approvals []Approval `json:"approvals,omitzero"` // with state: those that wait
	Session   *Record    `json:"session,omitempty"`  // with started and ended; with overloaded, your own that takes the most
	Approval  *Approval  `json:"approval,omitempty"` // with approval and answered
	Overload  *Overload  `json:"overload,omitempty"` // with overloaded, and with state if it is so
	Time      time.Time  `json:"time,omitzero"`      // with state: when that was, by the clock of the machine
	Ended     []Record   `json:"ended,omitempty"`    // with state, if the watch has a since: what is over since then
}

// Overload says that a machine has too much to do, and what is missing.
type Overload struct {
	Why    string  `json:"why"`
	Memory int64   `json:"memory,omitempty"` // bytes, all that there is
	Free   int64   `json:"free,omitempty"`
	Busy   float64 `json:"busy,omitempty"` // as in info
}

const (
	LowMemory   = "memory"
	NoProcessor = "processor"
)

func (o Overload) String() string {
	if o.Why == LowMemory {
		return fmt.Sprintf("only %s of %s memory left", Bytes(o.Free), Bytes(o.Memory))
	}
	return fmt.Sprintf("its processors have %.0f times the work that they can do", o.Busy)
}

const (
	EventState    = "state"
	EventStarted  = "started"
	EventEnded    = "ended"
	EventApproval = "approval"
	EventAnswered = "answered"
	EventOverload = "overloaded"
	EventRelieved = "relieved"
)

// Approval is a command that waits for the yes of the owner.
type Approval struct {
	ID      string    `json:"id"`
	Command []string  `json:"command"`
	Expires time.Time `json:"expires"`
}

// ApprovalRe is what the id of an approval looks like. It goes into a line that
// a person is asked to run.
var ApprovalRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
