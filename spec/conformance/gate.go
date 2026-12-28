package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/TheAlphaOnes/hop/spec"
)

// patience is how long a gate may say nothing when an answer is due.
const patience = 20 * time.Second

type object = map[string]any

// line is what the kit reads of each answer. It does not use the types of hop, or
// a mistake in them would pass.
type line struct {
	Session  string          `json:"session"`
	Took     *int64          `json:"took"`
	Keep     int             `json:"keep"`
	Terminal bool            `json:"terminal"`
	Out      []byte          `json:"out"`
	Err      []byte          `json:"err"`
	Pos      int64           `json:"pos"`
	Event    *event          `json:"event"`
	End      *end            `json:"end"`
	OK       json.RawMessage `json:"ok"`
	Error    *problem        `json:"error"`
}

type event struct {
	Type     string
	Sessions []struct{ ID string }
	Session  struct{ ID string }
	Time     string
	Ended    []struct{ ID string }
}

type end struct {
	Reason string
	Code   int
}

type problem struct {
	Code, Message string
	Supported     []int
}

func (p *problem) Error() string { return p.Code + ": " + p.Message }

// gate starts a connection to the gate under test with a command.
type gate struct {
	command []string
	frame   *jsonschema.Resolved
	info    *jsonschema.Resolved
}

func newGate(command []string) (*gate, error) {
	g := &gate{command: command}
	for name, to := range map[string]**jsonschema.Resolved{"frame": &g.frame, "info": &g.info} {
		var s jsonschema.Schema
		if err := json.Unmarshal(spec.Schema, &s); err != nil {
			return nil, err
		}
		s.Ref = "#/$defs/" + name
		var err error
		if *to, err = s.Resolve(nil); err != nil {
			return nil, err
		}
	}
	return g, nil
}

// connection is one request and its answer.
type connection struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	schema *jsonschema.Resolved
}

func (g *gate) connect() (*connection, error) {
	c := &connection{cmd: exec.Command(g.command[0], g.command[1:]...), schema: g.frame}
	c.cmd.Stderr = os.Stderr
	var err error
	if c.in, err = c.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	c.out = bufio.NewReader(out)
	return c, c.cmd.Start()
}

// ask opens a connection with a request.
func (g *gate) ask(request object) (*connection, error) {
	c, err := g.connect()
	if err != nil {
		return nil, err
	}
	if _, said := request["v"]; !said {
		request["v"] = 1
	}
	return c, c.send(request)
}

func (c *connection) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = c.in.Write(append(b, '\n'))
	return err
}

// cut is a lost connection: nobody says goodbye.
func (c *connection) cut() {
	c.cmd.Process.Kill()
	c.cmd.Wait()
}

func (c *connection) next() (line, error) {
	timer := time.AfterFunc(patience, func() { c.cmd.Process.Kill() })
	b, err := c.out.ReadBytes('\n')
	if !timer.Stop() {
		return line{}, fmt.Errorf("no line in %s", patience)
	}
	if err != nil {
		return line{}, fmt.Errorf("the connection ended without a last line (%w)", err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return line{}, fmt.Errorf("not JSON: %.200s", b)
	}
	if err := c.schema.Validate(v); err != nil {
		return line{}, fmt.Errorf("not in the schema: %.200s: %w", b, err)
	}
	var l line
	return l, json.Unmarshal(b, &l)
}

// result is what a session said on one connection.
type result struct {
	out, err []byte
	pos      int64
	end      end
}

// first reads the answer to a start or an attach.
func (c *connection) first() (line, error) {
	l, err := c.next()
	switch {
	case err != nil:
		return l, err
	case l.Error != nil:
		return l, l.Error
	case l.Session == "" || l.Took == nil:
		return l, errors.New("the first answer needs session and took")
	}
	return l, nil
}

// rest reads until the end, or until enough says so.
func (c *connection) rest(r *result, enough func() bool) error {
	for enough == nil || !enough() {
		l, err := c.next()
		if err != nil {
			return err
		}
		if l.Error != nil {
			return l.Error
		}
		if len(l.Out)+len(l.Err) > 0 {
			if l.Pos <= r.pos {
				return fmt.Errorf("pos went from %d to %d", r.pos, l.Pos)
			}
			r.pos = l.Pos
		}
		r.out, r.err = append(r.out, l.Out...), append(r.err, l.Err...)
		if l.End != nil {
			r.end = *l.End
			c.in.Close()
			return nil
		}
	}
	return nil
}

// run starts a command and waits for its end.
func (g *gate) run(request object) (result, error) {
	var r result
	request["op"] = "start"
	c, err := g.ask(request)
	if err != nil {
		return r, err
	}
	defer c.cut()
	if _, err := c.first(); err != nil {
		return r, err
	}
	return r, c.rest(&r, nil)
}

// one is a request with one answer.
func (g *gate) one(request object, answer any) error {
	c, err := g.ask(request)
	if err != nil {
		return err
	}
	defer c.cut()
	for {
		l, err := c.next()
		switch {
		case err != nil:
			return err
		case l.Error != nil:
			return l.Error
		case l.OK != nil && answer != nil:
			return json.Unmarshal(l.OK, answer)
		case l.OK != nil:
			return nil
		}
	}
}

// refused checks that an error has one of the codes.
func refused(err error, codes ...string) error {
	var p *problem
	if !errors.As(err, &p) {
		return fmt.Errorf("want the error %v, got %v", codes, err)
	}
	for _, code := range codes {
		if p.Code == code {
			return nil
		}
	}
	return fmt.Errorf("want the error %v, got %w", codes, p)
}
