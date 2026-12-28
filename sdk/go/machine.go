package hop

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"time"
)

// Machine is a paired machine.
type Machine struct {
	Name string // its name on this computer
	hop  *Hop
}

// Options are for Start, Run and Attach. The zero value is fine for most.
type Options struct {
	// Stdin is copied to the command. With Pipe, write to Session.Stdin. With nil
	// the input is empty. If reading it fails, the session is left and Wait gives
	// that error, so half an input never looks like a whole one.
	Stdin io.Reader
	// Stdout and Stderr get the output, both from the same goroutine. With Pipe,
	// read it from the session. With nil it is thrown away, but Run collects it.
	Stdout, Stderr io.Writer
	// OnLink tells when the connection is lost (false) and back (true). Between
	// them nothing is lost, only late.
	OnLink func(connected bool)
	// Watch is for Attach: only look, and take the session from nobody.
	Watch bool

	// Attach ignores what follows.

	Dir  string            // in the shared folder, which is also the default
	Env  map[string]string // only in the sandbox
	Host bool              // outside the sandbox; the owner approves each command, unless full
	// Logins of the machine that the command can use without seeing the key.
	Logins []string
	// Agent works in place of a command, which is nil then.
	Agent *Agent
	// Keep is how long the command lives on without a connection. 0 is the
	// default: a week. Below 0, it ends with the connection.
	Keep time.Duration
	// Timeout ends the command. 0 is never. Like Keep, it is
	// rounded up to seconds.
	Timeout time.Duration
	// Restart starts it again when the machine restarts, so it is only for what may run
	// twice. An agent goes on with its talk. The new session has Replaces. Not with
	// Stdin. It fails with CodeUnavailable when nothing there could do it.
	Restart bool
	// ID can be chosen: 16 to 64 random hex digits. Starting the same again with
	// it, after an error, never runs the command twice.
	ID string
}

// Agent is a task for a coding agent that works on the machine by itself, in the
// sandbox. The owner prepares it there with `hop login`. Its output is its answer.
type Agent struct {
	Name  string `json:"name"`            // claude or codex
	Task  string `json:"task"`            // all that it needs to know; it can't ask
	Model string `json:"model,omitempty"` // what the agent chooses if empty
	// Branch gives it a git branch and a copy of its own. It needs Options.Dir.
	// SessionInfo has the name.
	Branch   bool    `json:"branch,omitempty"`
	Continue string  `json:"continue,omitempty"` // ID of an earlier session, to go on with its talk
	Budget   float64 `json:"budget,omitempty"`   // in US dollars, only for claude
	JSON     bool    `json:"json,omitempty"`     // its events as JSON lines, in place of text
	Browser  bool    `json:"browser,omitempty"`  // a browser on the machine, to look at the web app that it works on
	Machines bool    `json:"machines,omitempty"` // it can work on those that its machine is linked to, with full rights there
	// Chat is a file in the shared folder with a talk of this agent, to go on with
	// it. The machine takes it away when it was used. Not together with Continue.
	Chat string `json:"chat,omitempty"`
}

// keepLost is long enough for a computer that sleeps over a holiday.
const keepLost = 7 * 24 * time.Hour

// stopTime is how long a best-effort stop may take when the caller is already
// on its way out.
const stopTime = 2 * time.Second

// Pipe connects Stdin, Stdout or Stderr of the options with the session.
var Pipe io.ReadWriter = pipe{}

type pipe struct{ io.ReadWriter }

// Shell makes a command of a text for /bin/sh.
func Shell(text string) []string { return []string{"/bin/sh", "-c", text} }

// Start gives a session when the machine has started the command. Like with
// net.Dialer, the context is only for that and does not end the session later.
// If it ends before, a command that has started anyway is stopped, unless you
// chose the ID and so can find it.
func (m *Machine) Start(ctx context.Context, command []string, o Options) (*Session, error) {
	chosen := o.ID != ""
	if !chosen {
		b := make([]byte, 16)
		rand.Read(b)
		o.ID = hex.EncodeToString(b)
	}
	begun := ctx.Err() == nil
	s, err := m.open(ctx, request{"op": "start", "command": command, "dir": o.Dir, "env": o.Env, "host": o.Host,
		"agent": o.Agent, "logins": o.Logins,
		"input": o.Stdin != nil, "keep": seconds(max(cmp.Or(o.Keep, keepLost), 0)),
		"timeout": seconds(o.Timeout), "restart": o.Restart, "id": o.ID}, o)
	if err != nil && begun && err == ctx.Err() && !chosen {
		m.giveUp(o.ID)
	}
	return s, err
}

// giveUp stops a command that nobody waits for any more. It is best-effort and
// does not wait long: the caller is already on its way out. The stop can overtake
// the start, or get lost, so it asks again for a moment.
func (m *Machine) giveUp(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), stopTime)
	defer cancel()
	for range 4 {
		if m.Stop(ctx, id) == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Attach goes on with a session, also one that has ended, from 0 or a Position.
// Only one program is attached at a time, so another one should Detach before.
// The context is as for Start.
func (m *Machine) Attach(ctx context.Context, id string, from int64, o Options) (*Session, error) {
	return m.open(ctx, request{"op": "attach", "session": id, "from": from, "watch": o.Watch}, o)
}

// seconds rounds up, because 0 means something else than a short time.
func seconds(d time.Duration) int64 {
	if d < 0 {
		return -1 // hop refuses it
	}
	return int64(math.Ceil(d.Seconds()))
}

// Result is the end of a command, and the output that went to no writer.
type Result struct {
	End
	Stdout, Stderr []byte
}

// Run waits for the end of a command. Another exit code than 0 is no error. With
// an error, the result has the output until then. When the context ends, Run
// stops the command and returns the context's error. For one that goes on, use
// Start.
func (m *Machine) Run(ctx context.Context, command []string, o Options) (Result, error) {
	var stdout, stderr bytes.Buffer
	if o.Stdin == Pipe { // there is no session to use it with
		o.Stdin = nil
	}
	if o.Stdout == nil || o.Stdout == Pipe {
		o.Stdout = &stdout
	}
	if o.Stderr == nil || o.Stderr == Pipe {
		o.Stderr = &stderr
	}
	s, err := m.Start(ctx, command, o)
	if err != nil {
		return Result{}, err
	}
	end, err := s.Wait(ctx)
	if ctx.Err() != nil && err == ctx.Err() {
		s.on.giveUp(s.ID)
		s.abandon()
	} else {
		s.Detach()
	}
	return Result{end, stdout.Bytes(), stderr.Bytes()}, err
}

// SessionInfo is a session in a list.
type SessionInfo struct {
	ID             string // for Attach, Logs and Stop
	Command        []string
	Dir            string
	Host           bool
	State          string // starting, running, ended, lost
	End            *End   // nil while it runs
	Started, Ended time.Time
	Agent, Task    string // when an agent works in place of a command
	Branch         string // of the agent, if it has its own
	Talk           string // id that the agent gave its talk, if it is known
	Replaces       string // ID of the one whose place it took after a restart of the machine
	Uses           *Uses  // what its processes take, while it lives; nil when unknown
}

// Uses is what the processes of a session take now.
type Uses struct {
	Memory    int64 // bytes, without what programs share
	Processes int
}

// Sessions lists those that this computer started, newest first.
func (m *Machine) Sessions(ctx context.Context) ([]SessionInfo, error) {
	a, err := ask[struct{ Sessions []SessionInfo }](ctx, m.hop, request{"op": "sessions", "machine": m.Name}, nil)
	return a.Sessions, err
}

// Logs is output of a session, and the position for the next one.
type Logs struct {
	Stdout, Stderr []byte
	Position       int64       // for the next Logs or Attach
	Session        SessionInfo // its state
}

// Logs reads the output so far without attaching: from 0 or a position, and
// about max bytes, or all with 0.
func (m *Machine) Logs(ctx context.Context, id string, from, max int64) (l Logs, err error) {
	a, err := ask[struct {
		Session SessionInfo
		Pos     int64
	}](ctx, m.hop, request{"op": "logs", "machine": m.Name, "session": id, "from": from, "max": max}, func(f frame) {
		l.Stdout, l.Stderr = append(l.Stdout, f.Out...), append(l.Stderr, f.Err...)
	})
	l.Session, l.Position = a.Session, a.Pos
	return l, err
}

// Stop ends a session, and returns when it is over.
func (m *Machine) Stop(ctx context.Context, id string) error {
	_, err := ask[struct{}](ctx, m.hop, request{"op": "stop", "machine": m.Name, "session": id}, nil)
	return err
}

// Info is the state of a machine, and what this computer may do there.
type Info struct {
	Name, System, Arch string
	Hop                string   // version
	Mode               string   // read-only, sandbox, host, full
	Network            bool     // in the sandbox
	Hosts              []string // that it can reach without Network
	Logins             []string // agents that are ready to work
	Folder             string   // the shared one
	Read               []string // folders the sandbox can read
	Sandbox            string   // why there is none
	Sessions           int      // that run now
	Limits             Limits   // 0 is no limit
	Load               string   // for people
	Cores              int      // 0 when unknown
	Busy               *float64 // load of the last minute for each core, 1 is all in use; nil when unknown
	Memory, Free       int64    // bytes; in a container, its share
	Overload           string   // what it has too little of: memory, processor or nothing
	Can                []string // the requests and features it knows, such as "watch"; nil with an older hop
}

// Limits are how many sessions this computer can have at once, and the time and
// bytes of output for each. 0 is no limit.
type Limits struct {
	Sessions int           // at the same time
	Time     time.Duration // for one session
	Output   int64         // bytes for one session
	// For one session too. A machine leaves some memory for itself, so this is often not 0.
	Memory    int64 // bytes
	Processes int
}

// UnmarshalJSON reads the seconds that hop sends as a Duration.
func (l *Limits) UnmarshalJSON(b []byte) error {
	var raw struct{ Sessions, Seconds, Output, Memory, Processes int64 }
	err := json.Unmarshal(b, &raw)
	*l = Limits{int(raw.Sessions), time.Duration(raw.Seconds) * time.Second, raw.Output, raw.Memory, int(raw.Processes)}
	return err
}

// Info gives the state of the machine, and what this computer may do there.
func (m *Machine) Info(ctx context.Context) (Info, error) {
	return ask[Info](ctx, m.hop, request{"op": "info", "machine": m.Name}, nil)
}

// File is an entry of a folder.
type File struct {
	Name     string
	Kind     string // file, folder, link, other
	Size     int64  // in bytes
	Modified time.Time
}

// List gives what is in a folder; "" is the shared one. It says true when there
// is more than it gives.
func (m *Machine) List(ctx context.Context, path string) ([]File, bool, error) {
	a, err := ask[struct {
		Files []File
		More  bool
	}](ctx, m.hop, request{"op": "list", "machine": m.Name, "path": path}, nil)
	return a.Files, a.More, err
}

// ReadFile gives a file of up to 4 MiB. Use a command for a larger one.
func (m *Machine) ReadFile(ctx context.Context, path string) ([]byte, error) {
	a, err := ask[struct{ Data []byte }](ctx, m.hop, request{"op": "read", "machine": m.Name, "path": path}, nil)
	return a.Data, err
}

// WriteFile replaces a file at once, so nobody sees half of it. Up to 4 MiB.
func (m *Machine) WriteFile(ctx context.Context, path string, data []byte) error {
	_, err := ask[struct{}](ctx, m.hop, request{"op": "write", "machine": m.Name, "path": path, "data": data}, nil)
	return err
}
