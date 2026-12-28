//go:build linux || darwin

package machine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"time"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/session"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// A job that takes the machine down with it must not do that for ever.
const (
	mostAgain = 5
	againTime = time.Hour
)

// checkRestart says no now, and not after a restart, when nobody would hear it.
func (c *visit) checkRestart(req proto.Request) error {
	switch {
	case !req.Restart:
		return nil
	case req.Input || req.Terminal != nil || req.Aside || req.Keep == 0:
		return proto.NewProblem(proto.BadRequest, "only a job can start again after a restart: one without input or a terminal, that lives on without a connection")
	case req.Host && c.grant.Mode != ModeFull:
		return proto.NewProblem(proto.Forbidden, "the owner approves each command outside of the sandbox, so it can't start again by itself")
	}
	// In a container, only hop serve comes back.
	if err := autostartJobs(); err != nil && servingPID() == 0 {
		return proto.NewProblem(proto.Unavailable, "nothing on this machine would start the job again after a restart: %v", err)
	}
	return nil
}

// StartAgain starts the jobs that a restart of the machine ended, if their client wanted
// that. Each is a new request of that client: only its rights of now count.
func StartAgain() error {
	unlock, err := store.Lock("again") // hop serve and the system can ask at the same time
	if err != nil {
		return err
	}
	defer unlock()
	all, err := session.All("")
	if err != nil {
		return err
	}
	waiting := false
	for _, old := range slices.Backward(all) { // the oldest first
		req, ok := session.SavedRequest(old.ID)
		switch {
		case !ok:
			continue
		case old.Lives():
			waiting = true
			continue
		case old.End == nil || old.End.Reason != proto.EndLost: // hop was killed right after it noted the end
			if err := session.ForgetRequest(old.ID); err != nil {
				return err
			}
			continue
		}
		id, err := startAgain(old, req, all)
		message := "the machine restarted; it goes on as job " + id
		if err != nil {
			message = "the machine restarted, and hop did not start it again: " + err.Error()
			audit.Note(old.Peer, "again", old.ID, "refused or failed: "+err.Error())
		} else {
			waiting = true
		}
		if err := updateState(func(*State) error { return session.Settle(old.ID, message) }); err != nil {
			return err
		}
	}
	if !waiting {
		return removeAutostartOf(jobsService)
	}
	return nil
}

func startAgain(old proto.Record, req proto.Request, all []proto.Record) (string, error) {
	if tooOften(old, all) {
		return "", fmt.Errorf("it was lost %d times within an hour", mostAgain)
	}
	s, err := LoadState()
	if err != nil {
		return "", err
	}
	peer, known := s.Peers[old.Peer]
	if !known {
		return "", noAccess()
	}
	c := &visit{state: s, peer: old.Peer, grant: s.GrantOf(old.Peer), who: peer.Name + " (" + old.Peer + ")"}
	// Always the same id for the same job: when hop is killed right here, the next try
	// finds what this one started.
	sum := sha256.Sum256([]byte("again " + old.ID))
	req.ID = hex.EncodeToString(sum[:16])
	if err := audit.Note(c.who, "again", old.ID+" as "+req.ID+": "+describe(req), "asked"); err != nil {
		return "", err
	}
	return req.ID, c.begin(req, old.ID)
}

// goOn is the request for an agent that was in the middle of its task.
func goOn(req proto.Request, lost string) proto.Request {
	if req.Agent == nil || lost == "" {
		return req
	}
	a := *req.Agent
	a.Continue, a.Chat = lost, ""
	a.Task = "The machine restarted while you worked on this. See what is done already, and finish it. Programs that you started are gone. The task was:\n\n" + a.Task
	req.Agent, req.Dir = &a, ""
	return req
}

// tooOften follows a job back through those that it replaces.
func tooOften(r proto.Record, all []proto.Record) bool {
	n := 0
	for {
		if d := time.Since(r.Started); d < 0 || d > againTime { // a clock can also go back
			return false
		}
		if n++; n == mostAgain {
			return true
		}
		i := slices.IndexFunc(all, func(o proto.Record) bool { return o.ID == r.Replaces })
		if i < 0 {
			return false
		}
		r = all[i]
	}
}

// startAgainAside does it in a process of its own, without the variables of the terminal
// in which the owner started hop serve.
func startAgainAside() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--home", store.Home, "again")
	cmd.Env, cmd.Dir, cmd.Stderr = plainEnv(), "/", os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Run()
}
