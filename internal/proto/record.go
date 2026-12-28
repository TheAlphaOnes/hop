package proto

import (
	"fmt"
	"time"
)

func (r Record) String() string {
	s := r.State
	if r.End != nil {
		s += ", " + r.End.String()
	}
	if r.Uses != nil {
		s += ", " + r.Uses.String()
	}
	return fmt.Sprintf("%s  %s  started %s  %s", r.ID, s, r.Started.Local().Format("2006-01-02 15:04:05"), r.What())
}

// What says what runs: the command, or the task of the agent.
func (r Record) What() string {
	what := QuoteCommand(r.Command)
	if r.Agent != "" {
		what = fmt.Sprintf("%s: %q", r.Agent, r.Task)
	}
	if r.Branch != "" {
		what += "  on " + r.Branch
	}
	return what
}

// Record is what stays of a session on disk.
type Record struct {
	ID      string     `json:"id"`
	Peer    string     `json:"peer"`
	Command []string   `json:"command"`
	Dir     string     `json:"dir"`
	Host    bool       `json:"host,omitempty"`
	State   string     `json:"state"` // starting, running, ended, lost
	End     *End       `json:"end,omitempty"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	PID     int        `json:"pid,omitempty"`
	Began   int64      `json:"began,omitempty"` // of the process, to know it again
	Agent   string     `json:"agent,omitempty"`
	Task    string     `json:"task,omitempty"`
	Branch  string     `json:"branch,omitempty"`
	Thread  string     `json:"thread,omitempty"` // first job of the same talk
	Talk    string     `json:"talk,omitempty"`   // id that the agent gave the talk, if hop knows it

	Replaces string `json:"replaces,omitempty"` // the job that a restart of the machine ended

	Uses *Uses `json:"uses,omitempty"` // now; never on disk

	Terminal bool `json:"terminal,omitempty"`
	Aside    bool `json:"aside,omitempty"` // a step of hop itself, which is no news
}

const (
	StateStarting = "starting"
	StateRunning  = "running"
	StateEnded    = "ended"
	StateLost     = "lost"
)

// Uses is what the processes of a session take.
type Uses struct {
	Memory    int64         `json:"memory"` // bytes, without what programs share
	Processes int           `json:"processes"`
	CPU       time.Duration `json:"-"` // that they had so far
}

func (u Uses) String() string { return Bytes(u.Memory) }

// Bytes is how people read a number of bytes.
func Bytes(bytes int64) string {
	if bytes < 1<<30 {
		return fmt.Sprintf("%d MB", bytes>>20)
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
}

func (r Record) Lives() bool { return r.State == StateRunning || r.State == StateStarting }
