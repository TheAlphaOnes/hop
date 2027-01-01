//go:build linux || darwin

package cli

import (
	"context"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/session"
)

// lookHere gives nothing when nobody has access: then this computer only
// controls others, and has no sandbox to complain about.
func lookHere() (*hereStatus, []trouble, error) {
	s, err := machine.LoadState()
	if err != nil || len(s.Peers) == 0 {
		return nil, nil, err
	}
	set, err := machine.LoadSettings()
	if err != nil {
		return nil, nil, err
	}
	h := &hereStatus{Mode: s.Mode, Folder: s.Workspace, Access: len(s.Peers), Waiting: waiting(s), Autostart: machine.StartsAgain()}
	all, err := session.All("")
	if err != nil {
		return nil, nil, err
	}
	for _, r := range all {
		if r.Lives() {
			h.Running++
		}
	}
	free, err := machine.Serving()
	if err != nil {
		return nil, nil, err
	}
	if free == nil {
		h.Listens = set.Get("listen")
	} else {
		free.Close()
	}
	var problems []trouble
	direct, walled := false, false
	for id, p := range s.Peers {
		direct = direct || p.Key != ""
		mode := s.GrantOf(id).Mode
		walled = walled || mode == machine.ModeSandbox || mode == machine.ModeHost
	}
	if direct && h.Listens == "" {
		problems = append(problems, trouble{"hop does not listen, so paired computers can't come in", "run `hop share --direct` for another computer, or `hop serve`"})
	}
	if direct && h.Listens != "" && !machine.AnswersQUIC(context.Background(), h.Listens) {
		problems = append(problems, trouble{"hop does not answer over UDP, so there is no QUIC, only TCP", "run `hop serve --stop`, then `hop serve`, and look at what it says"})
	}
	if why := sandbox.Ready(); why == nil {
		h.Sandbox = sandbox.Kind()
	} else if walled {
		problems = append(problems, trouble{"the sandbox does not work here, so agents can run nothing in it: " + why.Error(), "or run `hop mode full`, if this machine is all for agents"})
	}
	if h.Waiting > 0 {
		problems = append(problems, trouble{"a command waits for your yes", "run `hop approve`"})
	}
	return h, problems, nil
}
