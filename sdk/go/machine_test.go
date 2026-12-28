package hop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// box is the machine of sdk/testing/machine.sh.
func box(t *testing.T) *Machine {
	t.Helper()
	if os.Getenv("HOP_HOME") == "" {
		t.Skip("needs a machine: run ../testing/machine.sh go test ./...")
	}
	t.Parallel()
	return (&Hop{Program: os.Getenv("HOP_BIN"), Home: os.Getenv("HOP_HOME")}).Machine("box")
}

func run(t *testing.T, command []string, o Options) Result {
	t.Helper()
	r, err := box(t).Run(t.Context(), command, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func begin(t *testing.T, m *Machine, command []string, o Options) *Session {
	t.Helper()
	s, err := m.Start(t.Context(), command, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Detach()
		m.Stop(context.Background(), s.ID)
	})
	return s
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func TestMachineRun(t *testing.T) {
	r := run(t, Shell(`printf 'a\000\377b'; printf 'oops\n' >&2; exit 7`), Options{})
	if string(r.Stdout) != "a\x00\xffb" || string(r.Stderr) != "oops\n" || r.Reason != "exit" || r.Code != 7 || r.Success() {
		t.Fatalf("%+v", r)
	}
}

func TestMachineArguments(t *testing.T) {
	args := []string{"two words", `"double" 'single'`, "$HOME `id` $(id)", "", "*", `back\slash`, "Привет 你好 🐇", "line\nbreak", "--flag"}
	m := box(t)
	if err := m.WriteFile(t.Context(), "arguments/x", nil); err != nil {
		if r, err := m.Run(t.Context(), []string{"mkdir", "arguments"}, Options{}); err != nil || !r.Success() {
			t.Fatal(r, err)
		}
	}
	r, err := m.Run(t.Context(), append([]string{"/bin/sh", "-c", `pwd; printf '%s' "$A B"; printf '[%s]' "$@"`, "sh"}, args...),
		Options{Dir: "arguments", Env: map[string]string{"A": "ä $A 'x'"}})
	want := "/arguments\nä $A 'x' B[" + strings.Join(args, "][") + "]"
	if err != nil || !strings.HasSuffix(string(r.Stdout), want) {
		t.Fatalf("%v\n%q\n%q", err, r.Stdout, want)
	}
}

func TestMachineLargeInput(t *testing.T) {
	data := random(5 << 20)
	r := run(t, []string{"cat"}, Options{Stdin: bytes.NewReader(data)})
	if !r.Success() || !bytes.Equal(r.Stdout, data) {
		t.Fatalf("%d of %d bytes came back, %+v", len(r.Stdout), len(data), r.End)
	}
}

func TestMachineDeafCommand(t *testing.T) {
	m := box(t)
	s := begin(t, m, Shell("sleep 1; exit 4"), Options{Stdin: Pipe})
	wrote := make(chan error, 1)
	go func() {
		// Until it fails: hop takes input that nobody reads from a moment before the
		// end is here, so any one write can still be fine, as with a pipe.
		b, err := make([]byte, 1<<20), error(nil)
		for err == nil {
			_, err = s.Stdin.Write(b)
		}
		wrote <- err
	}()
	soon(t, "Wait", func() {
		if end, err := s.Wait(t.Context()); err != nil || end.Code != 4 {
			t.Error(end, err)
		}
		if err := <-wrote; !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("Write: %v", err)
		}
	})
}

// Stop must work while the input waits, because it does not go that way.
func TestMachineStop(t *testing.T) {
	s := begin(t, box(t), []string{"sleep", "60"}, Options{Stdin: Pipe})
	go s.Stdin.Write(make([]byte, 5<<20))
	time.Sleep(300 * time.Millisecond)
	soon(t, "Stop", func() {
		if err := s.Stop(t.Context()); err != nil {
			t.Error(err)
		}
		if end, err := s.Wait(t.Context()); err != nil || end.Reason != "stopped" {
			t.Error(end, err)
		}
	})
}

func TestMachineFiles(t *testing.T) {
	m, data := box(t), random(4<<20) // as large as a file can be
	if err := m.WriteFile(t.Context(), "ü file.bin", data); err != nil {
		t.Fatal(err)
	}
	got, err := m.ReadFile(t.Context(), "ü file.bin")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	files, more, err := m.List(t.Context(), "")
	i := slices.IndexFunc(files, func(f File) bool { return f.Name == "ü file.bin" })
	if err != nil || more || i < 0 || files[i].Kind != "file" || files[i].Size != 4<<20 || time.Since(files[i].Modified) > time.Minute {
		t.Fatalf("%+v %v %v", files, more, err)
	}
	_, err = m.ReadFile(t.Context(), "missing")
	wantCode(t, err, CodeNotFound)
	wantCode(t, m.WriteFile(t.Context(), "large", make([]byte, 4<<20+1)), CodeLimit)
}

// Another program goes on with a session, from what the first one saved.
func TestMachineRestart(t *testing.T) {
	m := box(t)
	const lines = 300
	s := begin(t, m, Shell(`i=0; while [ $i -lt 300 ]; do echo "out $i"; echo "err $i" >&2; i=$((i+1)); [ $((i%50)) = 0 ] && sleep 0.1; done; exit 5`), Options{Stdout: Pipe, Stderr: Pipe})
	var stdout, stderr bytes.Buffer
	take := func(o Output) {
		if o.Stderr {
			stderr.Write(o.Data)
		} else {
			stdout.Write(o.Data)
		}
	}
	id, from := s.ID, int64(0)
	for stdout.Len() < 1000 { // in the middle, however many pieces it came in
		o, err := s.Next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		take(o)
		from = s.Position()
	}
	time.Sleep(50 * time.Millisecond) // hop has read on, and the position must not show it
	if s.Position() != from {
		t.Fatal("the position moved past output that nobody got")
	}
	s.Detach()

	second := (&Hop{Program: os.Getenv("HOP_BIN"), Home: os.Getenv("HOP_HOME")}).Machine("box")
	for end := (End{}); end.Reason == ""; { // leaves some more times
		s, err := second.Attach(t.Context(), id, from, Options{Stdout: Pipe, Stderr: Pipe})
		if err != nil {
			t.Fatal(err)
		}
		if s.ID != id || s.Position() != from {
			t.Fatalf("session %s at %d, want %s at %d", s.ID, s.Position(), id, from)
		}
		for range 100 {
			var o Output
			if o, err = s.Next(t.Context()); err != nil {
				break
			}
			take(o)
		}
		if from = s.Position(); err == io.EOF {
			if end, err = s.Wait(t.Context()); err != nil || end.Code != 5 {
				t.Fatal(end, err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		s.Detach()
	}
	var wantOut, wantErr strings.Builder
	for i := range lines {
		fmt.Fprintf(&wantOut, "out %d\n", i)
		fmt.Fprintf(&wantErr, "err %d\n", i)
	}
	if stdout.String() != wantOut.String() || stderr.String() != wantErr.String() {
		t.Fatalf("got %d and %d bytes, want %d and %d", stdout.Len(), stderr.Len(), wantOut.Len(), wantErr.Len())
	}

	// It has ended, and can still be read.
	logs, err := second.Logs(t.Context(), id, 0, 0)
	if err != nil || string(logs.Stdout) != wantOut.String() || logs.Position != from || logs.Session.State != "ended" || logs.Session.End.Code != 5 {
		t.Fatalf("%d bytes, %+v, %v", len(logs.Stdout), logs.Session, err)
	}
	if part, err := second.Logs(t.Context(), id, logs.Position, 0); err != nil || len(part.Stdout) != 0 {
		t.Fatal(len(part.Stdout), err)
	}
}

// A conversation in lines of JSON, as with an agent.
func TestMachineConversation(t *testing.T) {
	s := begin(t, box(t), Shell(`while read -r line; do echo "{\"got\":$line}"; done; echo bye >&2`), Options{Stdin: Pipe, Stdout: Pipe})
	out := bufio.NewScanner(s.Stdout)
	for i := range 20 {
		if err := json.NewEncoder(s.Stdin).Encode(map[string]int{"n": i}); err != nil {
			t.Fatal(err)
		}
		if !out.Scan() || out.Text() != fmt.Sprintf(`{"got":{"n":%d}}`, i) {
			t.Fatalf("%q %v", out.Text(), out.Err())
		}
	}
	s.Stdin.Close()
	if _, err := s.Stdin.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	if end, err := s.Wait(t.Context()); err != nil || !end.Success() {
		t.Fatal(end, err)
	}
}

func TestMachineSignal(t *testing.T) {
	m := box(t)
	for sig, want := range map[Signal]string{Interrupt: "INT\n", Terminate: "TERM\n"} {
		s := begin(t, m, Shell(`trap 'echo INT; exit 9' INT; trap 'echo TERM; exit 9' TERM; echo ready; while :; do sleep 0.05; done`), Options{Stdout: Pipe})
		if o, err := s.Next(t.Context()); err != nil || string(o.Data) != "ready\n" {
			t.Fatal(o, err)
		}
		if err := s.Signal(sig); err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(s.Stdout)
		if end, err := s.Wait(t.Context()); err != nil || end.Reason != "exit" || end.Code != 9 || string(b) != want {
			t.Fatalf("%s: %+v %v %q", sig, end, err, b)
		}
	}
}

func TestMachineTimeout(t *testing.T) {
	begun := time.Now()
	r := run(t, []string{"sleep", "60"}, Options{Timeout: 500 * time.Millisecond}) // becomes a second, not 0
	if took := time.Since(begun); r.Reason != "timeout" || took > 15*time.Second {
		t.Fatalf("%+v after %s", r, took)
	}
}

func TestMachineRunContext(t *testing.T) {
	m := box(t)
	id := fmt.Sprintf("%x", random(16))
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	r, err := m.Run(ctx, Shell("echo hi; sleep 60"), Options{ID: id})
	if err != context.DeadlineExceeded || string(r.Stdout) != "hi\n" || r.Success() {
		t.Fatalf("%+v %v", r, err)
	}
	all, err := m.Sessions(t.Context())
	i := slices.IndexFunc(all, func(i SessionInfo) bool { return i.ID == id })
	if err != nil || i < 0 || all[i].State != "ended" || all[i].End == nil || all[i].End.Reason != "stopped" || all[i].Command[2] != "echo hi; sleep 60" {
		t.Fatalf("%+v %v", all, err)
	}
}

// Who watches takes the session from nobody.
func TestMachineWatch(t *testing.T) {
	m := box(t)
	s := begin(t, m, []string{"cat"}, Options{Stdin: Pipe, Stdout: Pipe, OnLink: func(bool) { t.Error("the first one lost the session") }})
	w, err := m.Attach(t.Context(), s.ID, 0, Options{Watch: true, Stdout: Pipe})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Detach()
	if _, err := w.Stdin.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	s.Stdin.Write([]byte("hi"))
	for _, s := range []*Session{s, w} {
		if o, err := s.Next(t.Context()); err != nil || string(o.Data) != "hi" {
			t.Fatal(o, err)
		}
	}
}

func TestMachineNews(t *testing.T) {
	m := box(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	id, seen := "", []string{}
	for n, err := range m.hop.Watch(ctx, m.Name) {
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case n.Type == "state":
			id = begin(t, m, Shell("exit 3"), Options{}).ID
		case n.Session != nil && n.Session.ID == id:
			seen = append(seen, n.Type)
		}
		if slices.Contains(seen, "ended") {
			break
		}
	}
	if !slices.Equal(seen, []string{"started", "ended"}) {
		t.Fatal(seen)
	}
}

func TestMachineErrors(t *testing.T) {
	m := box(t)
	_, err := m.hop.Machine("nobody").Info(t.Context())
	wantCode(t, err, CodeNotFound)
	_, err = m.Attach(t.Context(), "0123456789abcdef", 0, Options{})
	wantCode(t, err, CodeNotFound)
	_, err = m.Run(t.Context(), Shell("true"), Options{Timeout: -time.Millisecond})
	wantCode(t, err, CodeBadRequest)
	_, err = m.Run(t.Context(), []string{"true"}, Options{Dir: "missing"})
	wantCode(t, err, CodeNotFound)
	wantCode(t, m.hop.Remove(t.Context(), "nobody"), CodeNotFound)
	if _, err = m.hop.Add(t.Context(), "no code", ""); err == nil {
		t.Error("a bad code was fine")
	}
}

func TestMachineApproval(t *testing.T) {
	m := box(t)
	// This is the owner, at the machine.
	if out, err := exec.Command(os.Getenv("HOP_BIN"), "--home", os.Getenv("HOP_TARGET"), "mode", "host").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	_, err := m.Run(t.Context(), []string{"id"}, Options{Host: true})
	e := wantCode(t, err, CodeApprovalRequired)
	if e.Approval == "" || !strings.Contains(e.Message, e.Approval) {
		t.Fatalf("%+v", e)
	}
	_, err = m.Start(t.Context(), []string{"id"}, Options{Host: true, Keep: time.Hour})
	if again := wantCode(t, err, CodeApprovalRequired); again.Approval != e.Approval {
		t.Fatal("the same command needs another approval")
	}
}

func TestMachineInfo(t *testing.T) {
	m := box(t)
	i, err := m.Info(t.Context())
	if err != nil || i.Name == "" || i.Folder != os.Getenv("HOP_FOLDER") || i.Limits.Sessions != 0 || i.Limits.Time != 0 || i.Limits.Output != 0 || i.Memory == 0 || i.Limits.Memory == 0 || i.Cores == 0 || i.Busy == nil || !slices.Contains(i.Can, "watch") {
		t.Fatalf("%+v %v", i, err)
	}
	v, err := m.hop.Version(t.Context())
	if err != nil || v.Version != i.Hop || !slices.Contains(v.Protocol, 1) {
		t.Fatalf("%+v %v", v, err)
	}
	all, err := m.hop.Machines(t.Context())
	if err != nil || len(all) != 1 || all[0].Name != "box" || fmt.Sprint(all[0].Port) != os.Getenv("HOP_PORT") || time.Since(all[0].Seen) > time.Hour {
		t.Fatalf("%+v %v", all, err)
	}
}

// Nothing would start hop again on the machine of these tests, so it says no. That shows
// that it was asked.
func TestMachineStartAgain(t *testing.T) {
	m := box(t)
	_, err := m.Start(t.Context(), Shell("true"), Options{Restart: true})
	wantCode(t, err, CodeUnavailable)
	_, err = m.Start(t.Context(), Shell("cat"), Options{Restart: true, Stdin: Pipe})
	wantCode(t, err, CodeBadRequest)
}

func TestMachineAgent(t *testing.T) {
	m := box(t)
	if i, err := m.Info(t.Context()); err != nil || !slices.Equal(i.Logins, []string{"claude"}) {
		t.Fatal(i, err)
	}
	r, err := m.Run(t.Context(), nil, Options{Agent: &Agent{Name: "claude", Task: "say 'hi' $x", Model: "m1", Budget: 0.5, JSON: true}})
	if err != nil {
		t.Fatal(err)
	}
	if out := string(r.Stdout); !r.Success() || !strings.Contains(out, "--model m1 --max-budget-usd 0.5 --output-format stream-json") ||
		!strings.HasSuffix(out, " -- say 'hi' $x\nkey hidden\n") {
		t.Fatalf("%v %s", r.End, out)
	}
	all, err := m.Sessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(i SessionInfo) bool { return i.Agent == "claude" && i.Task == "say 'hi' $x" })
	if i < 0 {
		t.Fatal(all)
	}
	if r, err := m.Run(t.Context(), nil, Options{Agent: &Agent{Name: "claude", Task: "more", Continue: all[i].ID}}); err != nil || !strings.Contains(string(r.Stdout), "--resume") {
		t.Fatalf("%s", r.Stdout)
	}
	if r, err := m.Run(t.Context(), Shell("echo ${ANTHROPIC_API_KEY:+key}"), Options{Logins: []string{"claude"}}); err != nil || string(r.Stdout) != "key\n" {
		t.Fatal(r, err)
	}
	var e *Error
	if _, err := m.Run(t.Context(), nil, Options{Agent: &Agent{Name: "codex", Task: "x"}}); !errors.As(err, &e) || e.Code != "forbidden" {
		t.Fatal(err)
	}
}
