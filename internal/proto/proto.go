// Package proto is what the two sides say to each other. See docs/protocol.md.
package proto

import (
	"encoding/json"
	"fmt"
	"time"
)

// Agent asks for a coding agent in place of a command. The machine knows how to
// start it, so its log says what was asked and not how.
type Agent struct {
	Name     string  `json:"name"`
	Task     string  `json:"task"`
	Model    string  `json:"model,omitempty"`
	Branch   bool    `json:"branch,omitempty"`   // work on a git branch of its own
	Continue string  `json:"continue,omitempty"` // session of an agent that ended
	Budget   float64 `json:"budget,omitempty"`   // US dollars
	JSON     bool    `json:"json,omitempty"`     // its own events in place of text
	Chat     string  `json:"chat,omitempty"`     // file in the shared folder with a talk to go on with; the machine takes it away
	Browser  bool    `json:"browser,omitempty"`  // it can open web pages, such as the app that it works on
	Machines bool    `json:"machines,omitempty"` // it can work on the machines that its own machine knows
}

func (e End) String() string {
	s := ""
	switch e.Reason {
	case EndExit:
		return fmt.Sprintf("exit code: %d", e.Code)
	case EndSignal:
		s = "ended by a signal"
	case EndTimeout, EndStopped, EndOutput, EndTooMuch:
		s = "stopped"
	default:
		s = e.Reason
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// The protocol of docs/protocol.md.
const (
	Version   = 1
	maxLine   = 8 << 20
	ChunkSize = 32 << 10
	// InputWindow is how much input may wait for an answer.
	InputWindow = 1 << 20
	// Both sides send something at least this often, so a dead connection shows.
	PingEvery = 15 * time.Second
	DeadAfter = 60 * time.Second
	// DepthVariable tells hop in a session through how many machines the work came.
	DepthVariable = "HOP_DEPTH"
)

// Request is the first line of a connection.
type Request struct {
	V        int               `json:"v"`
	Op       string            `json:"op"`
	Machine  string            `json:"machine,omitempty"`  // only for `hop api`
	Machines []string          `json:"machines,omitempty"` // only for watch of `hop api`; none is all
	Name     string            `json:"name,omitempty"`     // only for `hop api`
	Code     string            `json:"code,omitempty"`     // only for `hop api`
	Key      string            `json:"key,omitempty"`
	Client   string            `json:"client,omitempty"`
	Path     string            `json:"path,omitempty"`
	Data     []byte            `json:"data,omitempty"`
	Command  []string          `json:"command,omitempty"`
	Dir      string            `json:"dir,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Host     bool              `json:"host,omitempty"`
	Input    bool              `json:"input,omitempty"`
	Keep     int               `json:"keep,omitempty"`    // seconds
	Timeout  int               `json:"timeout,omitempty"` // seconds
	ID       string            `json:"id,omitempty"`
	Session  string            `json:"session,omitempty"`
	From     int64             `json:"from,omitempty"`
	Max      int64             `json:"max,omitempty"`
	Watch    bool              `json:"watch,omitempty"`
	Since    time.Time         `json:"since,omitzero"` // with watch: the time of an earlier state of this machine
	Port     int               `json:"port,omitempty"`
	Quick    bool              `json:"quick,omitempty"`  // info without the load, which takes a moment
	Agent    *Agent            `json:"agent,omitempty"`  // in place of command
	Logins   []string          `json:"logins,omitempty"` // keys of the owner to use, unseen

	Tail  int64 `json:"tail,omitempty"`  // with attach: only about the last bytes, in place of from
	Aside bool  `json:"aside,omitempty"` // with start: a step of hop itself, forgotten once its end was seen

	Restart bool `json:"restart,omitempty"` // with start: again after a restart of the machine

	Depth int `json:"depth,omitempty"` // with start: through how many machines this work came already

	Terminal *Terminal `json:"terminal,omitempty"` // with start: a terminal in place of pipes
}

// Frame is one line of the answer. End, OK or Error is the last one. A watch of
// `hop api` tells of errors of one machine too, which have its name and are not.
type Frame struct {
	V       int             `json:"v,omitempty"`
	Session string          `json:"session,omitempty"`
	Took    *int64          `json:"took,omitempty"`
	Keep    int             `json:"keep,omitempty"` // seconds, with the first answer
	Out     []byte          `json:"out,omitempty"`
	Err     []byte          `json:"err,omitempty"`
	Pos     int64           `json:"pos,omitempty"`
	Link    string          `json:"link,omitempty"` // only from `hop api`: lost, back
	End     *End            `json:"end,omitempty"`
	OK      json.RawMessage `json:"ok,omitempty"`
	Error   *Problem        `json:"error,omitempty"`

	Terminal bool `json:"terminal,omitempty"` // with the first answer: the session has one

	Event   *Event `json:"event,omitempty"`   // of a watch
	Machine string `json:"machine,omitempty"` // only from `hop api`: whose news, or the one that a selector chose
}

func (f *Frame) Last() bool { return f.End != nil || f.OK != nil || f.Error != nil && f.Machine == "" }

// InputFrame is each line that the client sends after an attach.
type InputFrame struct {
	In     []byte `json:"in,omitempty"`
	At     *int64 `json:"at,omitempty"`
	EOF    bool   `json:"eof,omitempty"`
	Signal string `json:"signal,omitempty"`
	Size   *Size  `json:"size,omitempty"` // of the terminal, when it changed
}

// End tells how a session ended.
type End struct {
	Reason  string `json:"reason"`
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

const (
	EndExit    = "exit"
	EndSignal  = "signal"
	EndStopped = "stopped"
	EndTimeout = "timeout"
	EndOutput  = "output_limit"
	EndTooMuch = "resource_limit" // more memory or processes than the owner allows
	EndLost    = "lost"
	EndFailed  = "failed"
)

func (p *Problem) Error() string { return p.Message }

func (l *Lines) Send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.W.Write(append(b, '\n'))
	return err
}
