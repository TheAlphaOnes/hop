package proto

import (
	"errors"
	"fmt"
)

// Problem is an error that a program can act on.
type Problem struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Approval  string `json:"approval,omitempty"`
	Supported []int  `json:"supported,omitempty"`
}

const (
	BadRequest       = "bad_request"
	WrongVersion     = "version"
	NoAccess         = "no_access"
	Forbidden        = "forbidden"
	ApprovalRequired = "approval_required"
	NotFound         = "not_found"
	OverLimit        = "limit"
	Unavailable      = "unavailable"
	InternalError    = "internal"
	TakenOver        = "taken_over"
	// These two come from the client, never from a machine.
	Unreachable = "unreachable"
	WrongHost   = "wrong_host_key"
)

func NewProblem(code, format string, a ...any) *Problem {
	return &Problem{Code: code, Message: fmt.Sprintf(format, a...)}
}

func AsProblem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	return NewProblem(InternalError, "%v", err)
}
