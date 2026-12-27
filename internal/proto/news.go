package proto

import (
	"regexp"
	"time"
)

// Event is one piece of news of a watch: state, started, ended, approval or
// answered. The first one is the state.
type Event struct {
	Type      string     `json:"type"`
	Sessions  []Record   `json:"sessions,omitzero"`  // with state: those that live, newest first
	Approvals []Approval `json:"approvals,omitzero"` // with state: those that wait
	Session   *Record    `json:"session,omitempty"`  // with started and ended
	Approval  *Approval  `json:"approval,omitempty"` // with approval and answered
}

const (
	EventState    = "state"
	EventStarted  = "started"
	EventEnded    = "ended"
	EventApproval = "approval"
	EventAnswered = "answered"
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
