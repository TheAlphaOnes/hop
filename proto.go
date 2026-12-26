package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// The protocol of docs/protocol.md.
const (
	protocolVersion = 1
	maxLine         = 8 << 20
	chunkSize       = 32 << 10
	// inputWindow is how much input may wait for an answer.
	inputWindow = 1 << 20
	// Both sides send something at least this often, so a dead connection shows.
	pingEvery = 15 * time.Second
	deadAfter = 60 * time.Second
)

// Request is the first line of a connection.
type Request struct {
	V       int               `json:"v"`
	Op      string            `json:"op"`
	Machine string            `json:"machine,omitempty"` // only for `hop api`
	Name    string            `json:"name,omitempty"`    // only for `hop api`
	Code    string            `json:"code,omitempty"`    // only for `hop api`
	Key     string            `json:"key,omitempty"`
	Client  string            `json:"client,omitempty"`
	Path    string            `json:"path,omitempty"`
	Data    []byte            `json:"data,omitempty"`
	Command []string          `json:"command,omitempty"`
	Dir     string            `json:"dir,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Host    bool              `json:"host,omitempty"`
	Input   bool              `json:"input,omitempty"`
	Keep    int               `json:"keep,omitempty"`    // seconds
	Timeout int               `json:"timeout,omitempty"` // seconds
	ID      string            `json:"id,omitempty"`
	Session string            `json:"session,omitempty"`
	From    int64             `json:"from,omitempty"`
	Max     int64             `json:"max,omitempty"`
	Watch   bool              `json:"watch,omitempty"`
	Agent   *Agent            `json:"agent,omitempty"`  // in place of command
	Logins  []string          `json:"logins,omitempty"` // keys of the owner to use, unseen
}

// Frame is one line of the answer. End, OK or Error is the last one.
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
}

func (f *Frame) last() bool { return f.End != nil || f.OK != nil || f.Error != nil }

// InputFrame is each line that the client sends after an attach.
type InputFrame struct {
	In     []byte `json:"in,omitempty"`
	At     *int64 `json:"at,omitempty"`
	EOF    bool   `json:"eof,omitempty"`
	Signal string `json:"signal,omitempty"`
}

// End tells how a session ended.
type End struct {
	Reason  string `json:"reason"`
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

const (
	endExit    = "exit"
	endSignal  = "signal"
	endStopped = "stopped"
	endTimeout = "timeout"
	endOutput  = "output_limit"
	endLost    = "lost"
	endFailed  = "failed"
)

// Problem is an error that a program can act on.
type Problem struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Approval  string `json:"approval,omitempty"`
	Supported []int  `json:"supported,omitempty"`
}

func (p *Problem) Error() string { return p.Message }

const (
	badRequest       = "bad_request"
	wrongVersion     = "version"
	noAccess         = "no_access"
	forbidden        = "forbidden"
	approvalRequired = "approval_required"
	notFound         = "not_found"
	overLimit        = "limit"
	unavailable      = "unavailable"
	internalError    = "internal"
	// These two come from the client, never from a machine.
	unreachable = "unreachable"
	wrongHost   = "wrong_host_key"
)

func problem(code, format string, a ...any) *Problem {
	return &Problem{Code: code, Message: fmt.Sprintf(format, a...)}
}

func asProblem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	return problem(internalError, "%v", err)
}

// lines writes one JSON object per line. Many goroutines may use it.
type lines struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lines) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.w.Write(append(b, '\n'))
	return err
}

var errLongLine = errors.New("line is too long")

// readLine never keeps more than maxLine in memory.
func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxLine {
			return nil, errLongLine
		}
		line = append(line, part...)
		if err == nil {
			return line, nil
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
	}
}

func readJSON(r *bufio.Reader, v any) error {
	line, err := readLine(r)
	if err != nil {
		return err
	}
	return json.Unmarshal(line, v)
}

// printable takes away what could control a terminal. Machines choose the text
// of their errors, and agents choose names and commands.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return '\uFFFD'
		}
		return r
	}, s)
}
