// Package hop runs commands and agents on your other computers, and keeps them
// running when the connection is lost.
//
// Each request starts the program hop (`hop api`), which does the rest: SSH,
// keys, and connecting again. So hop must be installed and the machine paired.
package hop

import (
	"context"
	"errors"
	"time"
)

// Hop says where the hop program is. The zero value takes hop from the PATH and
// uses its default home.
type Hop struct {
	Program string // the hop program; "" takes hop from the PATH
	Home    string // folder for hop's own files; "" uses hop's default
}

// Error is what hop or a machine answers when it can't do something.
type Error struct {
	Code     string // one of the constants, or one that is newer than them
	Message  string // for people
	Approval string // what the owner must allow, with CodeApprovalRequired
}

// Error gives the message, with a "hop: " prefix.
func (e *Error) Error() string { return "hop: " + e.Message }

// Codes of Error.Code.
const (
	CodeBadRequest       = "bad_request"
	CodeVersion          = "version"
	CodeNoAccess         = "no_access"
	CodeForbidden        = "forbidden"
	CodeApprovalRequired = "approval_required" // send the same again after the owner allowed it
	CodeNotFound         = "not_found"
	CodeLimit            = "limit"
	CodeUnavailable      = "unavailable"
	CodeInternal         = "internal"
	CodeTakenOver        = "taken_over" // another client attached to the session
	CodeUnreachable      = "unreachable"
	CodeWrongHostKey     = "wrong_host_key"
	CodeHopFailed        = "hop_failed" // hop is missing or broke, on this computer
)

// ErrDetached is what waits for a session gets after Detach.
var ErrDetached = errors.New("hop: the session was left")

// Version is that of hop, with the versions of the protocol that it speaks.
type Version struct {
	Version  string // of hop
	Protocol []int  // that it speaks
}

// Version asks the hop program for its version and the protocol versions it
// speaks.
func (h *Hop) Version(ctx context.Context) (Version, error) {
	return ask[Version](ctx, h, request{"op": "version"}, nil)
}

// MachineEntry is a paired machine in a list.
type MachineEntry struct {
	Name    string
	Address string // host or IP
	Port    int    // SSH port
	User    string // SSH user
	// Also has more addresses of the same machine, as host:port.
	Also []string
	// Seen is when it last answered this computer, or zero.
	Seen time.Time
}

// Machines lists the machines paired on this computer.
func (h *Hop) Machines(ctx context.Context) ([]MachineEntry, error) {
	a, err := ask[struct{ Machines []MachineEntry }](ctx, h, request{"op": "machines"}, nil)
	return a.Machines, err
}

// Add pairs a machine with the code that `hop share` shows there. Without a name
// it takes the one in the code.
func (h *Hop) Add(ctx context.Context, code, name string) (*Machine, error) {
	a, err := ask[struct{ Name string }](ctx, h, request{"op": "add", "code": code, "name": name}, nil)
	if err != nil {
		return nil, err
	}
	return h.Machine(a.Name), nil
}

// Remove ends the access to a machine, and the sessions there.
func (h *Hop) Remove(ctx context.Context, name string) error {
	_, err := ask[struct{}](ctx, h, request{"op": "remove", "machine": name}, nil)
	return err
}

// Machine does not connect, and does not look whether there is one.
func (h *Hop) Machine(name string) *Machine { return &Machine{Name: name, hop: h} }
