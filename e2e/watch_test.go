//go:build linux || darwin

package e2e

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// watching is a running `hop api` or `hop watch`, with its lines.
type watching struct {
	t     *testing.T
	in    io.WriteCloser
	lines chan string
}

// ofLoad is news that comes by itself when the computer of the tests is busy.
var ofLoad = regexp.MustCompile(`"type":"(overloaded|relieved)"|^\S+  box  (overload|relieved)`)

func (r *rig) running(home string, args ...string) *watching {
	r.t.Helper()
	cmd := exec.Command(r.bin, append([]string{"--home", home}, args...)...)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	lines := make(chan string, 100)
	go func() {
		defer close(lines)
		for s := bufio.NewScanner(out); s.Scan(); {
			if !ofLoad.MatchString(s.Text()) {
				lines <- s.Text()
			}
		}
		cmd.Wait()
	}()
	r.t.Cleanup(func() { cmd.Process.Kill() })
	return &watching{t: r.t, in: in, lines: lines}
}

func (r *rig) watch(home, request string) *watching {
	r.t.Helper()
	w := r.running(home, "api")
	io.WriteString(w.in, request+"\n")
	return w
}

const watchBox = `{"v":1,"op":"watch","machine":"box"}`

func (w *watching) line() (string, bool) {
	w.t.Helper()
	select {
	case line, open := <-w.lines:
		return line, open
	case <-time.After(30 * time.Second):
		w.t.Fatal("no news")
		return "", false
	}
}

func (w *watching) next() proto.Frame {
	w.t.Helper()
	line, open := w.line()
	if !open {
		w.t.Fatal("the watch ended")
	}
	var f proto.Frame
	if err := json.Unmarshal([]byte(line), &f); err != nil {
		w.t.Fatalf("%v: %s", err, line)
	}
	return f
}

// event wants the next line to be news of box of one kind.
func (w *watching) event(kind string) *proto.Event {
	w.t.Helper()
	f := w.next()
	if f.Machine != "box" || f.Event == nil || f.Event.Type != kind {
		b, _ := json.Marshal(f)
		w.t.Fatalf("want %s, got %s", kind, b)
	}
	return f.Event
}

func (w *watching) link(state string) {
	w.t.Helper()
	if f := w.next(); f.Machine != "box" || f.Link != state {
		b, _ := json.Marshal(f)
		w.t.Fatalf("want link %s, got %s", state, b)
	}
}

func (r *rig) job(home, command string) string {
	r.t.Helper()
	return strings.TrimSpace(r.ok(home, "start", "box", command))
}

func TestWatchTellsOfJobsAndApprovals(t *testing.T) {
	r := paired(t)
	r.ok(r.target, "mode", "host")
	before := r.job(r.agent, "sleep 30")
	r.ok(r.agent, "run", "box", "true") // over before the watch, so no news

	w := r.watch(r.agent, watchBox)
	state := w.event("state")
	if len(state.Sessions) != 1 || state.Sessions[0].ID != before || state.Approvals == nil || len(state.Approvals) != 0 {
		t.Fatalf("%+v", state)
	}

	id := r.job(r.agent, "sleep 1; exit 3")
	if s := w.event("started").Session; s.ID != id {
		t.Fatal(s)
	}
	if s := w.event("ended").Session; s.ID != id || s.State != "ended" || s.End.Code != 3 {
		t.Fatalf("%+v", s)
	}

	// One that is over between two looks is told as started and ended.
	r.ok(r.agent, "run", "box", "true")
	if a, b := w.event("started").Session.ID, w.event("ended").Session.ID; a != b {
		t.Fatal(a, b)
	}

	// A step of hop itself is no news.
	cmd := exec.Command(r.bin, "--home", r.agent, "api")
	cmd.Stdin = strings.NewReader(`{"v":1,"op":"start","machine":"box","aside":true,"keep":60,"command":["true"]}` + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}

	r.fails("needs approval", r.agent, "run", "--host", "box", "echo hi")
	a := w.event("approval").Approval
	if !strings.Contains(strings.Join(a.Command, " "), "echo hi") || a.Expires.Before(time.Now()) {
		t.Fatalf("%+v", a)
	}
	late := r.watch(r.agent, watchBox)
	if got := late.event("state").Approvals; len(got) != 1 || got[0].ID != a.ID {
		t.Fatal(got)
	}
	r.ok(r.target, "approve", "--deny", a.ID)
	if got := w.event("answered").Approval; got.ID != a.ID {
		t.Fatal(got)
	}

	// The end of the input ends it, with a last line.
	w.in.Close()
	if f := w.next(); f.OK == nil {
		t.Fatalf("%+v", f)
	}
	if line, open := w.line(); open {
		t.Fatal(line)
	}
}

func TestWatchComesBackAfterACut(t *testing.T) {
	r := paired(t)
	other := filepath.Join(r.dir, "same computer") // that is not cut off
	if err := os.MkdirAll(filepath.Join(other, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"machines.json", "keys/box", "keys/box.host"} { // not the socket of ssh
		b, err := os.ReadFile(filepath.Join(r.agent, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(other, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := newCutter(t, r.port)
	r.through(c)
	r.ok(r.agent, "run", "box", "true") // over before the watch, so no news
	id := r.job(r.agent, "sleep 30")
	w := r.watch(r.agent, watchBox)
	if got := w.event("state").Sessions; len(got) != 1 {
		t.Fatal(got)
	}
	c.setDown(true)
	w.link("lost")
	// While nobody can see it, one ends, and another one begins and ends.
	r.ok(other, "stop", "box", id)
	unseen := r.job(other, "exit 3")
	for began := time.Now(); !strings.Contains(r.ok(other, "jobs", "box"), "exit code: 3"); time.Sleep(100 * time.Millisecond) {
		if time.Since(began) > 10*time.Second {
			t.Fatal("it does not end")
		}
	}
	c.setDown(false)
	w.link("back")
	if got := w.event("state"); len(got.Sessions) != 0 || len(got.Ended) != 0 {
		t.Fatalf("%+v", got)
	}
	if s := w.event("ended").Session; s.ID != id || s.End == nil || s.End.Reason != proto.EndStopped {
		t.Fatalf("%+v", s)
	}
	if s := w.event("started").Session; s.ID != unseen {
		t.Fatalf("%+v", s)
	}
	if s := w.event("ended").Session; s.ID != unseen || s.End == nil || s.End.Code != 3 {
		t.Fatalf("%+v", s)
	}
	// After one more loss, nothing of it comes twice.
	c.setDown(true)
	w.link("lost")
	c.setDown(false)
	w.link("back")
	w.event("state")
	next := r.job(r.agent, "sleep 30")
	if s := w.event("started").Session; s.ID != next {
		t.Fatalf("%+v", s)
	}
}

func TestWatchOfAMachineThatNeverAnswers(t *testing.T) {
	r := fullRig(t)
	c := newCutter(t, r.port)
	c.setDown(true)
	r.through(c)
	w := r.watch(r.agent, watchBox)
	w.link("lost")
	c.setDown(false)
	w.link("back")
	w.event("state")
}

func TestRevokeEndsAWatch(t *testing.T) {
	r := fullRig(t)
	w := r.watch(r.agent, watchBox)
	w.event("state")
	r.ok(r.target, "revoke", regexp.MustCompile(`[0-9a-f]{8}`).FindString(r.ok(r.target, "peers")))
	f := w.next()
	if f.Machine != "box" || f.Error == nil || f.Error.Code != proto.NoAccess {
		b, _ := json.Marshal(f)
		t.Fatalf("%s", b)
	}
	// Nothing is left to watch, so it ends with that error.
	if f := w.next(); f.Machine != "" || f.Error == nil || f.Error.Code != proto.NoAccess {
		t.Fatalf("%+v", f)
	}
	if line, open := w.line(); open {
		t.Fatal(line)
	}
}

func TestWatchTellsOnlyTheOwnNews(t *testing.T) {
	r := fullRig(t)
	other := filepath.Join(r.dir, "other home")
	r.ok(other, "add", r.share("--mode", "host"))
	peers := regexp.MustCompile(`(?m)^[0-9a-f]{8}`).FindAllString(r.ok(r.target, "peers"), -1)
	if len(peers) != 2 {
		t.Fatal(peers)
	}
	theirs := r.watch(other, watchBox)
	theirs.event("state")

	secret := r.job(r.agent, "sleep 30")
	own := r.job(other, "true")
	seen := []string{theirs.event("started").Session.ID, theirs.event("ended").Session.ID}
	if !slices.Equal(seen, []string{own, own}) {
		t.Fatal(seen, secret)
	}
	late := r.watch(other, watchBox)
	if state := late.event("state"); len(state.Sessions) != 0 || len(state.Approvals) != 0 {
		t.Fatalf("%+v", state)
	}
}

func TestWatchOnTheCommandLine(t *testing.T) {
	r := fullRig(t)
	r.fails("there is no machine", r.agent, "watch", "nobody")
	r.fails("there is no machine", r.agent, "watch", "box,nobody")
	if f := r.watch(r.agent, `{"v":1,"op":"watch","machines":["box","nobody"]}`).next(); f.Error == nil || f.Error.Code != proto.NotFound {
		t.Fatalf("%+v", f)
	}

	id := r.job(r.agent, "sleep 30")
	people := r.running(r.agent, "watch")
	programs := r.running(r.agent, "watch", "--json", "box")
	programs.event("state")
	if line, _ := people.line(); !regexp.MustCompile(`^\d\d:\d\d:\d\d  box  runs     ` + id + `  sh: "sleep 30"$`).MatchString(line) {
		t.Fatal(line)
	}
	r.ok(r.agent, "stop", "box", id)
	if line, _ := people.line(); !strings.Contains(line, "box  ended    "+id+"  stopped") {
		t.Fatal(line)
	}
	if s := programs.event("ended").Session; s.ID != id {
		t.Fatal(s)
	}
}

// A watch of all machines follows the list: who is added joins, who is removed leaves.
func TestWatchFollowsTheListOfMachines(t *testing.T) {
	r := fullRig(t)
	w := r.watch(r.agent, `{"v":1,"op":"watch"}`)
	w.event("state")
	r.ok(r.agent, "rename", "box", "other")
	if f := w.next(); f.Machine != "other" || f.Event == nil || f.Event.Type != proto.EventState {
		t.Fatalf("%+v", f)
	}
	id := strings.TrimSpace(r.ok(r.agent, "start", "other", "true"))
	// The old name is gone, so the news of the job comes once.
	for _, kind := range []string{proto.EventStarted, proto.EventEnded} {
		if f := w.next(); f.Machine != "other" || f.Event == nil || f.Event.Type != kind || f.Event.Session.ID != id {
			t.Fatalf("%+v", f)
		}
	}
}
