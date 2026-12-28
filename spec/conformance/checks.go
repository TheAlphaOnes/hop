package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// check is one rule of the protocol. needs is what the gate has to say in the
// "can" of its info, or the rule is not for it.
type check struct {
	level string
	needs []string
	rule  string
	run   func(g *gate) error
}

var checks = []check{
	{"core", nil, "info tells name, system, arch, mode and can", infoIsComplete},
	{"core", nil, "a version that the gate doesn't know gives the error version, with supported", otherVersion},
	{"core", nil, "an unknown op gives bad_request", unknownOp},
	{"core", nil, "a first line that is no request gives bad_request", noRequest},
	{"core", nil, "unknown fields are ignored", unknownFields},
	{"core", nil, "output, the error output and the exit code arrive", outputAndCode},
	{"core", nil, "arguments arrive as they are, without a shell", arguments},
	{"core", nil, "without input, the input of the program is empty", noInput},
	{"core", nil, "a program that is not there gives reason failed, or an error", noProgram},
	{"core", nil, "input arrives byte for byte, is confirmed with took, and ends", input},
	{"core", nil, "input that comes twice counts once", inputTwice},
	{"core", nil, "3 MB of output arrive in order", bigOutput},
	{"core", nil, "a signal reaches the program", signal},
	{"core", nil, "variables of the request reach the program", variables},
	{"sessions", []string{"attach"}, "after a lost connection, attach goes on with no byte lost or twice", goOn},
	{"sessions", []string{"attach"}, "after a lost connection, input goes on where took is", inputGoesOn},
	{"sessions", []string{"attach"}, "the same start twice starts one program", sameStart},
	{"sessions", []string{"attach"}, "the same id for another command gives bad_request", sameID},
	{"sessions", []string{"attach"}, "a session that ended can be read again", replay},
	{"sessions", []string{"attach"}, "a newer client takes over, and the older one gets taken_over", takeOver},
	{"sessions", []string{"attach"}, "a client that watches takes nothing over", watch},
	{"sessions", []string{"sessions", "stop"}, "stop ends a session, and sessions tells it", stop},
	{"sessions", []string{"logs"}, "logs gives the output so far, and a pos to go on from", logs},
	{"sessions", []string{"attach", "stop", "logs"}, "a session that is not there gives not_found", notFound},
	{"news", []string{"watch", "attach"}, "a watch tells what lives, and then what starts and ends", news},
	{"news", []string{"watch", "attach"}, "a watch with since tells what ended after that, if the state has a time", missed},
	{"files", []string{"list", "read", "write"}, "a file that is written can be listed and read", files},
	{"files", []string{"list", "read", "write"}, "nobody gets out of the shared folder with ..", outside},
	{"machines", []string{"machines"}, "work that came through too many machines is refused", tooDeep},
	{"restart", []string{"restart"}, "only a job can start again after a restart, and nothing with input", restartWithInput},
	{"terminal", []string{"terminal"}, "a session with a terminal has one, of the right size", terminal},
}

func sh(script string) []string { return []string{"/bin/sh", "-c", script} }

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func same(what string, got, want any) error {
	if fmt.Sprint(got) != fmt.Sprint(want) {
		return fmt.Errorf("%s is %.200q, want %.200q", what, fmt.Sprint(got), fmt.Sprint(want))
	}
	return nil
}

func infoIsComplete(g *gate) error {
	var got any
	if err := g.one(object{"op": "info"}, &got); err != nil {
		return err
	}
	if err := g.info.Validate(got); err != nil {
		return err
	}
	var room struct{ Memory, Free int64 }
	if err := g.one(object{"op": "info"}, &room); err != nil {
		return err
	}
	if room.Free > room.Memory {
		return fmt.Errorf("%d bytes are free, of %d", room.Free, room.Memory)
	}
	return nil
}

func otherVersion(g *gate) error {
	err := g.one(object{"v": 99, "op": "info"}, nil)
	if err := refused(err, "version"); err != nil {
		return err
	}
	var p *problem
	if errors.As(err, &p); !slices.Contains(p.Supported, 1) {
		return fmt.Errorf("supported is %v", p.Supported)
	}
	return nil
}

func unknownOp(g *gate) error {
	return refused(g.one(object{"op": "x-nobody-has-this"}, nil), "bad_request")
}

func noRequest(g *gate) error {
	c, err := g.connect()
	if err != nil {
		return err
	}
	defer c.cut()
	if _, err := c.in.Write([]byte("GET / HTTP/1.1\n")); err != nil {
		return err
	}
	l, err := c.next()
	if err != nil {
		return err
	}
	if l.Error == nil {
		return errors.New("no error")
	}
	return refused(l.Error, "bad_request")
}

func unknownFields(g *gate) error {
	return g.one(object{"op": "info", "x-new": object{"a": 1}}, nil)
}

func outputAndCode(g *gate) error {
	r, err := g.run(object{"command": sh("echo out; echo err >&2; exit 7")})
	return errors.Join(err, same("out", string(r.out), "out\n"), same("err", string(r.err), "err\n"), same("end", r.end, end{"exit", 7}))
}

func arguments(g *gate) error {
	r, err := g.run(object{"command": []string{"/usr/bin/printf", "%s|", "a b", "$HOME", "", ";", "ü\n"}})
	return errors.Join(err, same("out", string(r.out), "a b|$HOME||;|ü\n|"))
}

func noInput(g *gate) error {
	r, err := g.run(object{"command": sh("cat; echo over")})
	return errors.Join(err, same("out", string(r.out), "over\n"))
}

func noProgram(g *gate) error {
	r, err := g.run(object{"command": []string{"/no/such/program"}})
	var p *problem
	if errors.As(err, &p) || err == nil && r.end.Reason == "failed" {
		return nil
	}
	// A sandbox may only find out inside, and say it as a shell does.
	if err == nil && r.end.Reason == "exit" && r.end.Code != 0 {
		return nil
	}
	return fmt.Errorf("%v %+v", err, r.end)
}

// feed sends input and its end, and gives what the program made of it.
func feed(g *gate, pieces ...object) (result, int64, error) {
	var r result
	c, err := g.ask(object{"op": "start", "command": sh("cat"), "input": true})
	if err != nil {
		return r, 0, err
	}
	defer c.cut()
	if _, err := c.first(); err != nil {
		return r, 0, err
	}
	for _, p := range pieces {
		if err := c.send(p); err != nil {
			return r, 0, err
		}
	}
	var took int64
	for {
		l, err := c.next()
		if err != nil {
			return r, took, err
		}
		if l.Error != nil {
			return r, took, l.Error
		}
		if l.Took != nil {
			took = *l.Took
		}
		r.out = append(r.out, l.Out...)
		if l.End != nil {
			r.end = *l.End
			return r, took, nil
		}
	}
}

func input(g *gate) error {
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	r, took, err := feed(g, object{"in": all[:100], "at": 0}, object{}, object{"in": all[100:], "at": 100}, object{"eof": true, "at": 256})
	return errors.Join(err, same("out", string(r.out), string(all)), same("took", took, 256), same("end", r.end, end{"exit", 0}))
}

func inputTwice(g *gate) error {
	r, _, err := feed(g, object{"in": []byte("abc"), "at": 0}, object{"in": []byte("abc"), "at": 0}, object{"in": []byte("bcde"), "at": 1}, object{"eof": true, "at": 5})
	return errors.Join(err, same("out", string(r.out), "abcde"))
}

// numbers prints 6 digits and a line end, so many times.
func numbers(n int) string {
	return fmt.Sprintf(`awk 'BEGIN { for (i = 0; i < %d; i++) printf "%%06d\n", i }'`, n)
}

func inOrder(out []byte, n int) error {
	if len(out) != 7*n {
		return fmt.Errorf("got %d bytes, want %d", len(out), 7*n)
	}
	for i := range n {
		if want := fmt.Sprintf("%06d\n", i); string(out[7*i:7*i+7]) != want {
			return fmt.Errorf("line %d is %q", i, out[7*i:7*i+7])
		}
	}
	return nil
}

func bigOutput(g *gate) error {
	const n = 3 << 20 / 7
	r, err := g.run(object{"command": sh(numbers(n))})
	return errors.Join(err, inOrder(r.out, n))
}

func signal(g *gate) error {
	c, err := g.ask(object{"op": "start", "command": sh(`trap 'echo got it; exit 3' INT; echo ready; while :; do sleep 0.1; done`)})
	if err != nil {
		return err
	}
	defer c.cut()
	if _, err := c.first(); err != nil {
		return err
	}
	var r result
	if err := c.rest(&r, func() bool { return bytes.Contains(r.out, []byte("ready")) }); err != nil {
		return err
	}
	if err := c.send(object{"signal": "interrupt"}); err != nil {
		return err
	}
	err = c.rest(&r, nil)
	return errors.Join(err, same("out", string(r.out), "ready\ngot it\n"), same("end", r.end, end{"exit", 3}))
}

func variables(g *gate) error {
	r, err := g.run(object{"command": sh(`echo "$CHECK"`), "env": object{"CHECK": "a b"}})
	return errors.Join(err, same("out", string(r.out), "a b\n"))
}

// begin starts a session that goes on without a connection, and reads until enough.
func begin(g *gate, script string, input bool, enough string) (*connection, string, *result, error) {
	c, err := g.ask(object{"op": "start", "command": sh(script), "keep": 60, "input": input})
	if err != nil {
		return nil, "", nil, err
	}
	r := &result{}
	l, err := c.first()
	if err == nil && l.Keep < 1 {
		err = errors.New("keep is not in the first answer, so the session ends with the connection")
	}
	if err == nil {
		err = c.rest(r, func() bool { return bytes.Contains(r.out, []byte(enough)) })
	}
	if err != nil {
		c.cut()
	}
	return c, l.Session, r, err
}

func attach(g *gate, id string, more object) (*connection, line, error) {
	request := object{"op": "attach", "session": id}
	for k, v := range more {
		request[k] = v
	}
	c, err := g.ask(request)
	if err != nil {
		return nil, line{}, err
	}
	l, err := c.first()
	if err != nil {
		c.cut()
	}
	return c, l, err
}

func goOn(g *gate) error {
	const n = 30000
	script := numbers(n) + ` | while read -r l; do echo "$l"; case $l in *999) sleep 0.05;; esac; done`
	c, id, r, err := begin(g, script, false, "\n")
	if err != nil {
		return err
	}
	for cuts := 0; ; cuts++ {
		stopAt := len(r.out) + 40000
		if cuts == 4 {
			stopAt = 1 << 30
		}
		err := c.rest(r, func() bool { return len(r.out) >= stopAt })
		c.cut()
		if err != nil {
			return err
		}
		if r.end.Reason != "" {
			return errors.Join(inOrder(r.out, n), same("end", r.end, end{"exit", 0}))
		}
		if c, _, err = attach(g, id, object{"from": r.pos}); err != nil {
			return err
		}
	}
}

func inputGoesOn(g *gate) error {
	c, id, r, err := begin(g, "echo ready; cat", true, "ready\n")
	if err != nil {
		return err
	}
	err = c.send(object{"in": []byte("one two "), "at": 0})
	if err == nil {
		err = c.rest(r, func() bool { return bytes.Contains(r.out, []byte("two ")) })
	}
	c.cut()
	if err != nil {
		return err
	}
	c, l, err := attach(g, id, object{"from": r.pos})
	if err != nil {
		return err
	}
	defer c.cut()
	if err := same("took", *l.Took, 8); err != nil {
		return err
	}
	if err := errors.Join(c.send(object{"in": []byte("two three"), "at": 4}), c.send(object{"eof": true, "at": 13})); err != nil {
		return err
	}
	err = c.rest(r, nil)
	return errors.Join(err, same("out", string(r.out), "ready\none two three"))
}

func sameStart(g *gate) error {
	id := newID()
	request := func() object {
		return object{"op": "start", "id": id, "keep": 60, "command": sh("echo $$; sleep 1")}
	}
	var outs []string
	for range 2 {
		r, err := g.run(request())
		if err != nil {
			return err
		}
		outs = append(outs, string(r.out))
	}
	return same("the process of the second", outs[1], outs[0])
}

func sameID(g *gate) error {
	id := newID()
	if _, err := g.run(object{"id": id, "keep": 60, "command": sh("true")}); err != nil {
		return err
	}
	_, err := g.run(object{"id": id, "keep": 60, "command": sh("false")})
	return refused(err, "bad_request")
}

func replay(g *gate) error {
	c, id, r, err := begin(g, "echo one; echo two; exit 4", false, "one")
	if err != nil {
		return err
	}
	if r.end.Reason == "" {
		err = c.rest(r, nil)
	}
	c.cut()
	if err != nil {
		return err
	}
	c, _, err = attach(g, id, nil)
	if err != nil {
		return err
	}
	defer c.cut()
	var again result
	err = c.rest(&again, nil)
	return errors.Join(err, same("out", string(again.out), "one\ntwo\n"), same("end", again.end, end{"exit", 4}))
}

func takeOver(g *gate) error {
	old, id, r, err := begin(g, "echo ready; cat", true, "ready\n")
	if err != nil {
		return err
	}
	defer old.cut()
	c, _, err := attach(g, id, object{"from": r.pos})
	if err != nil {
		return err
	}
	defer c.cut()
	if err := refused(old.rest(&result{}, nil), "taken_over"); err != nil {
		return err
	}
	if err := errors.Join(c.send(object{"in": []byte("new"), "at": 0}), c.send(object{"eof": true, "at": 3})); err != nil {
		return err
	}
	err = c.rest(r, nil)
	return errors.Join(err, same("out", string(r.out), "ready\nnew"))
}

func watch(g *gate) error {
	c, id, r, err := begin(g, "echo ready; cat", true, "ready\n")
	if err != nil {
		return err
	}
	defer c.cut()
	w, _, err := attach(g, id, object{"watch": true})
	if err != nil {
		return err
	}
	defer w.cut()
	if err := errors.Join(w.send(object{"in": []byte("no"), "at": 0}), c.send(object{"in": []byte("yes"), "at": 0}), c.send(object{"eof": true, "at": 3})); err != nil {
		return err
	}
	var seen result
	err = errors.Join(c.rest(r, nil), w.rest(&seen, nil))
	return errors.Join(err, same("out", string(r.out), "ready\nyes"), same("what the watcher saw", string(seen.out), "ready\nyes"))
}

func stop(g *gate) error {
	c, id, _, err := begin(g, "echo ready; while :; do sleep 0.1; done", false, "ready")
	if err != nil {
		return err
	}
	c.cut()
	state := func() (string, error) {
		var answer struct {
			Sessions []struct {
				ID, State string
				End       *end
			}
		}
		if err := g.one(object{"op": "sessions"}, &answer); err != nil {
			return "", err
		}
		for _, s := range answer.Sessions {
			if s.ID != id {
				continue
			}
			if s.End != nil {
				return s.State + " " + s.End.Reason, nil
			}
			return s.State, nil
		}
		return "missing", nil
	}
	before, err := state()
	if err := errors.Join(err, same("the state before", before, "running")); err != nil {
		return err
	}
	if err := g.one(object{"op": "stop", "session": id}, nil); err != nil {
		return err
	}
	after, err := state()
	return errors.Join(err, same("the state after", after, "ended stopped"))
}

func logs(g *gate) error {
	c, id, _, err := begin(g, "echo one; read -r l; echo two", true, "one\n")
	if err != nil {
		return err
	}
	defer c.cut()
	read := func(from int64) (string, int64, error) {
		l, err := g.ask(object{"op": "logs", "session": id, "from": from})
		if err != nil {
			return "", 0, err
		}
		defer l.cut()
		var out []byte
		for {
			f, err := l.next()
			if err == nil && f.Error != nil {
				err = f.Error
			}
			if err != nil {
				return "", 0, err
			}
			out = append(out, f.Out...)
			if f.OK != nil {
				var answer struct{ Pos int64 }
				err := json.Unmarshal(f.OK, &answer)
				return string(out), answer.Pos, err
			}
		}
	}
	// The position has to come from the answer, so ask for it there.
	first, pos, err := read(0)
	if err := errors.Join(err, same("logs", first, "one\n")); err != nil {
		return err
	}
	if err := c.send(object{"in": []byte("\n"), "at": 0}); err != nil {
		return err
	}
	if err := c.rest(&result{}, nil); err != nil {
		return err
	}
	second, _, err := read(pos)
	return errors.Join(err, same("logs from pos", second, "two\n"))
}

func notFound(g *gate) error {
	for _, op := range []string{"attach", "stop", "logs"} {
		if err := refused(g.one(object{"op": op, "session": newID()}, nil), "not_found"); err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
	}
	return nil
}

func news(g *gate) error {
	c, old, _, err := begin(g, "echo ready; read -r l", true, "ready")
	if err != nil {
		return err
	}
	defer c.cut()
	w, err := g.ask(object{"op": "watch"})
	if err != nil {
		return err
	}
	defer w.cut()
	first, err := w.next()
	if err != nil {
		return err
	}
	if first.Event == nil || first.Event.Type != "state" || !slices.ContainsFunc(first.Event.Sessions, func(s struct{ ID string }) bool { return s.ID == old }) {
		return errors.New("the first line is not a state with the session that lives")
	}
	id := newID()
	if _, err := g.run(object{"id": id, "keep": 60, "command": sh("true")}); err != nil {
		return err
	}
	var told []string
	for !slices.Contains(told, "ended "+id) {
		l, err := w.next()
		if err != nil {
			return err
		}
		if l.Event != nil && l.Event.Session.ID == id { // others may work there too
			told = append(told, l.Event.Type+" "+l.Event.Session.ID)
		}
	}
	if err := same("the news", told, []string{"started " + id, "ended " + id}); err != nil {
		return err
	}
	return errors.Join(c.send(object{"in": []byte("\n"), "at": 0}), c.rest(&result{}, nil))
}

func files(g *gate) error {
	name, want := "conformance-"+newID(), []byte("a\x00b\n")
	if err := g.one(object{"op": "write", "path": name, "data": want}, nil); err != nil {
		return err
	}
	defer g.run(object{"command": []string{"rm", "-f", name}})
	var got struct{ Data []byte }
	if err := g.one(object{"op": "read", "path": name}, &got); err != nil {
		return err
	}
	var list struct {
		Files []struct{ Name, Kind string }
	}
	if err := g.one(object{"op": "list"}, &list); err != nil {
		return err
	}
	for _, f := range list.Files {
		if f.Name == name {
			return errors.Join(same("data", string(got.Data), string(want)), same("kind", f.Kind, "file"))
		}
	}
	return errors.New("the file is not in the list")
}

func outside(g *gate) error {
	for _, path := range []string{"../" + newID(), "a/../../" + newID()} {
		if err := refused(g.one(object{"op": "write", "path": path, "data": []byte("x")}, nil), "forbidden", "not_found", "bad_request"); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	return refused(g.one(object{"op": "read", "path": strings.Repeat("../", 30) + "etc/passwd"}, nil), "forbidden", "not_found", "bad_request")
}

// missed looks twice, as a client does that lost its connection in between.
func missed(g *gate) error {
	look := func(since string) (*event, error) {
		w, err := g.ask(object{"op": "watch", "since": since})
		if since == "" {
			w, err = g.ask(object{"op": "watch"})
		}
		if err != nil {
			return nil, err
		}
		defer w.cut()
		l, err := w.next()
		if err == nil && (l.Event == nil || l.Event.Type != "state") {
			err = errors.New("the first line is not a state")
		}
		return l.Event, err
	}
	first, err := look("")
	if err != nil || first.Time == "" {
		return err
	}
	if len(first.Ended) > 0 {
		return errors.New("a watch without since tells what ended")
	}
	id := newID()
	if _, err := g.run(object{"id": id, "keep": 60, "command": sh("true")}); err != nil {
		return err
	}
	second, err := look(first.Time)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(second.Ended, func(s struct{ ID string }) bool { return s.ID == id }) {
		return errors.New("the session that ended since then is missing")
	}
	return nil
}

func restartWithInput(g *gate) error {
	_, err := g.run(object{"command": sh("true"), "restart": true, "input": true, "keep": 60})
	return refused(err, "bad_request")
}

func tooDeep(g *gate) error {
	_, err := g.run(object{"command": sh("true"), "depth": 1000})
	return refused(err, "forbidden")
}

func terminal(g *gate) error {
	c, err := g.ask(object{"op": "start", "input": true, "terminal": object{"cols": 91, "rows": 33, "name": "xterm"}, "command": sh("stty size; read -r l; stty size")})
	if err != nil {
		return err
	}
	defer c.cut()
	l, err := c.first()
	if err != nil {
		return err
	}
	if !l.Terminal {
		return errors.New("terminal is not in the first answer")
	}
	var r result
	if err := c.rest(&r, func() bool { return bytes.Contains(r.out, []byte("33 91")) }); err != nil {
		return err
	}
	if err := c.send(object{"size": object{"cols": 70, "rows": 20}}); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond) // the size and the input take different ways to the program
	if err := c.send(object{"in": []byte("\n"), "at": 0}); err != nil {
		return err
	}
	err = c.rest(&r, nil)
	if err == nil && !bytes.Contains(r.out, []byte("20 70")) {
		err = fmt.Errorf("the new size did not arrive: %q", r.out)
	}
	return err
}
