package hop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary plays hop when HOP_FAKE is set, and --home says which one.
// Without a machine, the example uses it too.
func TestMain(m *testing.M) {
	if os.Getenv("HOP_FAKE") != "" {
		fake()
		return
	}
	os.Setenv("HOP_FAKE", "1")
	os.Setenv("GORACE", "atexit_sleep_ms=0") // else each fake takes a second to end
	dir, err := os.MkdirTemp("", "hop-go")
	if err != nil {
		panic(err)
	}
	if os.Getenv("HOP_HOME") == "" {
		self, _ := os.Executable()
		if err := os.Symlink(self, filepath.Join(dir, "hop")); err != nil {
			panic(err)
		}
		os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func fake() {
	in := bufio.NewReader(os.Stdin)
	first, _ := in.ReadString('\n')
	say := func(lines ...string) {
		for _, l := range lines {
			fmt.Println(l)
		}
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	const begin, end = `{"v":1,"session":"ab"}`, `{"end":{"reason":"exit","code":0},"pos":9}`
	home := "example"
	if len(os.Args) > 3 { // hop --home NAME api
		home = os.Args[2]
	}
	home, file, _ := strings.Cut(home, ":")
	switch home {
	case "example":
		say(begin, `{"out":"`+b64("hello from box\n")+`","pos":9}`, end)
	case "echo": // the request comes back as output
		say(begin, `{"out":"`+b64(first)+`","pos":9}`, end)
	case "watch":
		say(`{"machine":"box","event":{"type":"weather"}}`,
			`{"machine":"box","event":{"type":"state","sessions":[],"approvals":[],"new":1}}`,
			`{"machine":"box","link":"shaky"}`, `{"machine":"box","link":"lost"}`,
			`{"machine":"pi","error":{"code":"no_access","message":"revoked"}}`,
			`{"machine":"box","event":{"type":"approval","approval":{"id":"5b8e02c1","command":["x"],"expires":"2026-12-27T14:00:00Z"}}}`,
			`{"error":{"code":"no_access","message":"all are gone"}}`)
	case "watching": // until its input closes
		say(`{"machine":"box","event":{"type":"state","sessions":[],"approvals":[]}}`)
		io.Copy(io.Discard, in)
		say(`{"ok":{}}`)
	case "chosen": // a selector became a machine, and stop must go there
		switch {
		case !strings.Contains(first, `"op":"stop"`):
			say(`{"v":1,"session":"ab","machine":"pi"}`, end)
		case strings.Contains(first, `"machine":"pi"`):
			say(`{"ok":{}}`)
		default:
			say(`{"error":{"code":"not_found","message":"wrong machine"}}`)
		}
	case "overtaken": // the first stop comes before the machine knows the session
		if !strings.Contains(first, `"op":"stop"`) {
			io.Copy(io.Discard, in)
			return
		}
		if _, err := os.Stat(file); err == nil {
			os.WriteFile(file, []byte("stopped"), 0o600)
			say(`{"ok":{}}`)
			return
		}
		os.WriteFile(file, []byte("not yet"), 0o600)
		say(`{"error":{"code":"not_found","message":"no session"}}`)
	case "news":
		say(`{"news":1}`, `{}`, `{"v":1,"session":"ab","color":"red"}`, `{"news":[1,{}]}`, `{"link":"shaky"}`,
			`{"out":"aGk=","pos":5,"color":"red"}`, `{"end":{"reason":"melted","code":1,"color":"red"},"pos":5}`)
	case "error":
		say(`{"error":{"code":"brand_new","message":"no","approval":"5b","color":"red"}}`)
	case "late error":
		say(begin, `{"out":"aGk=","pos":5}`, `{"error":{"code":"unreachable","message":"gone"}}`)
	case "broken":
		say(begin, `{"out":"aGk=","pos":5}`, `this is not JSON`, end)
	case "crash":
		say(begin, `{"out":"aGk=","pos":5}`)
		fmt.Fprint(os.Stderr, strings.Repeat("noise ", 5000), "panic: it hurts\n")
		os.Exit(3)
	case "half":
		fmt.Print(begin, "\n", `{"out":"aGk`)
	case "long", "too long":
		n := maxLine - 100
		if home == "too long" {
			n = maxLine
		}
		say(`{"ok":{"data":"` + strings.Repeat("A", n/4*4) + `"}}`)
	case "mixed":
		say(begin, `{"out":"`+b64("abcd")+`","pos":1}`, `{"err":"`+b64("EFG")+`","pos":2}`,
			`{"link":"lost"}`, `{"link":"back"}`, `{"out":"`+b64("hi")+`","pos":3}`, end)
	case "flood":
		say(begin)
		go io.Copy(io.Discard, in)
		for i := 1; ; i++ {
			if _, err := fmt.Printf("{\"out\":\"%s\",\"pos\":%d}\n", b64(strings.Repeat("x", 999)), i); err != nil {
				return
			}
		}
	case "greedy": // takes a session, and then no input
		say(begin)
		time.Sleep(time.Minute)
	case "deaf": // says nothing and does not want to end
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(time.Minute)
	case "stays": // after its last line
		say(begin, end)
		time.Sleep(time.Minute)
	default:
		panic("there is no fake " + home)
	}
}

func fakeMachine(t *testing.T, name string) *Machine {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return (&Hop{Program: self, Home: name}).Machine("box")
}

func fakeSession(t *testing.T, name string, o Options) *Session {
	t.Helper()
	s, err := fakeMachine(t, name).Start(t.Context(), []string{"x"}, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Detach)
	return s
}

func wantCode(t *testing.T, err error, code string, texts ...string) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("got the error %v, want the code %s", err, code)
	}
	for _, text := range texts {
		if !strings.Contains(e.Message, text) {
			t.Errorf("%q does not have %q in it", e.Message, text)
		}
	}
	return e
}

func soon(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s waits for ever", what)
	}
}

func TestNews(t *testing.T) {
	t.Parallel()
	links := 0
	r, err := fakeMachine(t, "news").Run(t.Context(), nil, Options{OnLink: func(bool) { links++ }})
	if err != nil || string(r.Stdout) != "hi" || r.Reason != "melted" || r.Code != 1 || r.Success() || links != 0 {
		t.Fatalf("%+v %v, %d links", r, err, links)
	}
	_, err = fakeMachine(t, "error").Info(t.Context())
	if e := wantCode(t, err, "brand_new", "no"); e.Approval != "5b" {
		t.Fatalf("%+v", e)
	}
}

func TestBrokenHop(t *testing.T) {
	t.Parallel()
	for name, texts := range map[string][]string{
		"broken": {"can't be read"},
		"crash":  {"exit status 3", "panic: it hurts"},
		"half":   {"can't be read"},
	} {
		s := fakeSession(t, name, Options{Stdin: Pipe, Stdout: Pipe})
		soon(t, name, func() {
			b, err := io.ReadAll(s.Stdout)
			wantCode(t, err, CodeHopFailed, texts...)
			if want := map[bool]string{false: "hi", true: ""}[name == "half"]; string(b) != want {
				t.Errorf("%s: output %q", name, b)
			}
			_, err = s.Wait(t.Context())
			e := wantCode(t, err, CodeHopFailed, texts...)
			if len(e.Message) > 5000 {
				t.Errorf("the message has %d bytes", len(e.Message))
			}
			if _, err = s.Next(t.Context()); err == nil {
				t.Error("Next gives something after the end")
			}
			if _, err = s.Stdin.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
				t.Errorf("Write: %v", err)
			}
		})
	}
	r, err := fakeMachine(t, "late error").Run(t.Context(), nil, Options{})
	if wantCode(t, err, CodeUnreachable); string(r.Stdout) != "hi" {
		t.Errorf("the output until the error is %q", r.Stdout)
	}
	_, err = fakeMachine(t, "crash").Info(t.Context())
	wantCode(t, err, CodeHopFailed, "exit status 3")
}

func TestLongLine(t *testing.T) {
	t.Parallel()
	b, err := fakeMachine(t, "long").ReadFile(t.Context(), "x")
	if err != nil || len(b) < 6_000_000 {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
	_, err = fakeMachine(t, "too long").ReadFile(t.Context(), "x")
	wantCode(t, err, CodeHopFailed, "too long")
}

func TestHopMissing(t *testing.T) {
	t.Parallel()
	h := &Hop{Program: "/nonsense/hop"}
	_, err := h.Version(t.Context())
	wantCode(t, err, CodeHopFailed, "/nonsense/hop", "#install")
	_, err = h.Machine("box").Run(t.Context(), Shell("true"), Options{})
	wantCode(t, err, CodeHopFailed)
}

func TestRequest(t *testing.T) {
	t.Parallel()
	m := fakeMachine(t, "echo")
	for _, c := range []struct {
		o             Options
		keep, timeout float64
		input         bool
	}{
		{Options{}, 7 * 24 * 3600, 0, false},
		{Options{Keep: 500 * time.Millisecond, Timeout: time.Nanosecond, Stdin: Pipe}, 1, 1, false},
		{Options{Keep: -1, Timeout: 3 * time.Second, Stdin: strings.NewReader("")}, 0, 3, true},
		{Options{Keep: 61 * time.Second, Timeout: -time.Millisecond}, 61, -1, false}, // hop refuses it
	} {
		r, err := m.Run(t.Context(), Shell("a 'b'"), c.o)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(r.Stdout, &got); err != nil {
			t.Fatal(err)
		}
		if got["keep"] != c.keep || got["timeout"] != c.timeout || got["input"] != c.input || got["v"] != 1.0 ||
			got["machine"] != "box" || fmt.Sprint(got["command"]) != "[/bin/sh -c a 'b']" {
			t.Errorf("%+v became %v", c.o, got)
		}
	}
	_, err := m.Run(t.Context(), []string{"rm", "\xff"}, Options{})
	wantCode(t, err, CodeBadRequest, "UTF-8")
	wantCode(t, m.WriteFile(t.Context(), "\xff", nil), CodeBadRequest, "UTF-8")
}

func TestOneStream(t *testing.T) {
	t.Parallel()
	var links []bool
	s := fakeSession(t, "mixed", Options{Stdout: Pipe, Stderr: Pipe, OnLink: func(up bool) { links = append(links, up) }})
	for _, want := range []Output{{[]byte("abcd"), false, 1}, {[]byte("EFG"), true, 2}, {[]byte("hi"), false, 3}} {
		before := s.Position()
		o, err := s.Next(t.Context())
		if err != nil || string(o.Data) != string(want.Data) || o.Stderr != want.Stderr || o.Position != want.Position {
			t.Fatalf("got %+v %v, want %+v", o, err, want)
		}
		if before != want.Position-1 || s.Position() != want.Position {
			t.Fatalf("the position went from %d to %d", before, s.Position())
		}
	}
	if _, err := s.Next(t.Context()); err != io.EOF {
		t.Fatal(err)
	}
	if end, err := s.Wait(t.Context()); err != nil || !end.Success() || !slices.Equal(links, []bool{false, true}) {
		t.Fatal(end, err, links)
	}
}

func TestReaders(t *testing.T) {
	t.Parallel()
	s := fakeSession(t, "mixed", Options{Stdout: Pipe, Stderr: Pipe})
	two := make([]byte, 2)
	io.ReadFull(s.Stdout, two)
	if s.Position() != 0 {
		t.Fatal("the position moved with half a piece")
	}
	io.ReadFull(s.Stdout, two)
	if string(two) != "cd" || s.Position() != 1 {
		t.Fatalf("%q, position %d", two, s.Position())
	}
	// Stdout stops at the piece of Stderr, and the position stays before it.
	rest := make(chan string)
	go func() { b, _ := io.ReadAll(s.Stdout); rest <- string(b) }()
	select {
	case b := <-rest:
		t.Fatalf("Stdout went past Stderr with %q", b)
	case <-time.After(100 * time.Millisecond):
	}
	if s.Position() != 1 {
		t.Fatal("the position moved past output that nobody got")
	}
	b, err := io.ReadAll(s.Stderr)
	if out := <-rest; string(b) != "EFG" || err != nil || out != "hi" {
		t.Fatalf("%q %q %v", out, b, err)
	}
}

// Who asks for only one output is not held up by the other, and none by none.
func TestOneOutput(t *testing.T) {
	t.Parallel()
	soon(t, "the session", func() {
		s := fakeSession(t, "mixed", Options{Stdout: Pipe})
		b, err := io.ReadAll(s.Stdout)
		if string(b) != "abcdhi" || err != nil || s.Position() != 3 {
			t.Errorf("%q %v, position %d", b, err, s.Position())
		}
		if _, err := s.Stderr.Read(make([]byte, 1)); err != errNoPipe {
			t.Error(err)
		}
		s = fakeSession(t, "mixed", Options{})
		if end, err := s.Wait(t.Context()); err != nil || !end.Success() || s.Position() != 3 {
			t.Error(end, err)
		}
		if _, err := s.Next(t.Context()); err != errNoPipe {
			t.Error(err)
		}
	})
}

type badWriter struct{}

func (badWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWriters(t *testing.T) {
	t.Parallel()
	var both bytes.Buffer // one goroutine writes, so this needs no lock
	s := fakeSession(t, "mixed", Options{Stdout: &both, Stderr: &both})
	if _, err := s.Wait(t.Context()); err != nil || both.String() != "abcdEFGhi" || s.Position() != 3 {
		t.Fatal(both.String(), err, s.Position())
	}
	s = fakeSession(t, "mixed", Options{Stderr: badWriter{}})
	if _, err := s.Wait(t.Context()); err == nil || err.Error() != "disk full" || s.Position() != 1 {
		t.Fatal(err, s.Position())
	}
}

func TestBadInput(t *testing.T) {
	t.Parallel()
	r, w := io.Pipe()
	w.CloseWithError(io.ErrClosedPipe) // also the error that a closed session gives
	_, err := fakeMachine(t, "greedy").Run(t.Context(), nil, Options{Stdin: r})
	if err == nil || !strings.Contains(err.Error(), "can't read the input") {
		t.Fatal(err)
	}
}

func TestStopOvertakesStart(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "stop")
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := fakeMachine(t, "overtaken:"+file).Start(ctx, []string{"x"}, Options{}); err != context.DeadlineExceeded {
		t.Fatal(err)
	}
	if said, err := os.ReadFile(file); string(said) != "stopped" {
		t.Fatalf("%q %v", said, err)
	}
}

func TestContext(t *testing.T) {
	t.Parallel()
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fakeMachine(t, "echo").Info(gone); err != context.Canceled {
		t.Fatal(err)
	}
	for _, name := range []string{"deaf", "greedy"} { // killed, or ended by itself
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			soon(t, name, func() {
				if _, err := fakeMachine(t, name).Run(ctx, nil, Options{}); err != context.DeadlineExceeded {
					t.Errorf("Run: %v", err)
				}
				if err := fakeMachine(t, "deaf").Stop(ctx, "ab"); err != context.DeadlineExceeded {
					t.Errorf("Stop: %v", err)
				}
			})
		})
	}
	// The context of Start is over, and the session is not.
	ctx, cancel := context.WithCancel(t.Context())
	s, err := fakeMachine(t, "mixed").Start(ctx, nil, Options{})
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if end, err := s.Wait(t.Context()); err != nil || !end.Success() {
		t.Fatal(end, err)
	}
}

func TestWaitContext(t *testing.T) {
	t.Parallel()
	s := fakeSession(t, "mixed", Options{Stdout: Pipe, Stderr: Pipe})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Wait(ctx); err != context.DeadlineExceeded {
		t.Fatal(err) // nobody takes the output
	}
	if o, err := s.Next(ctx); err != nil || string(o.Data) != "abcd" {
		t.Fatal(o, err) // Wait took nothing away
	}
}

// Everything that waits must end when the session is left.
func TestDetachEndsAll(t *testing.T) {
	t.Parallel()
	s := fakeSession(t, "greedy", Options{Stdin: Pipe, Stdout: Pipe})
	errs := make(chan error)
	go func() { _, err := s.Stdin.Write(make([]byte, 5<<20)); errs <- err }()
	time.Sleep(100 * time.Millisecond) // the pipe is full now
	go func() { errs <- s.Signal(Interrupt) }()
	go func() { _, err := s.Stdout.Read(make([]byte, 1)); errs <- err }()
	go func() { _, err := s.Next(t.Context()); errs <- err }()
	go func() { _, err := s.Wait(t.Context()); errs <- err }()
	time.Sleep(50 * time.Millisecond)
	soon(t, "Detach", func() {
		s.Detach()
		s.Detach()
		closed, detached := 0, 0
		for range 5 {
			switch err := <-errs; {
			case errors.Is(err, io.ErrClosedPipe):
				closed++
			case err == ErrDetached:
				detached++
			}
		}
		if closed != 2 || detached != 3 {
			t.Errorf("%d and %d", closed, detached)
		}
	})
}

// This one has no t.Parallel, so nothing else of this package runs meanwhile.
func TestNothingStays(t *testing.T) {
	left := func() (all []string) {
		out, err := exec.Command("ps", "-A", "-o", "ppid=,pid=,stat=,command=").Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(out), "\n") {
			f := strings.Fields(l)
			if len(f) > 3 && f[0] == fmt.Sprint(os.Getpid()) && !strings.HasPrefix(f[3], "ps") && !strings.HasPrefix(f[3], "(ps") {
				all = append(all, l) // zombies are here too
			}
		}
		return all
	}
	busy := func() (string, bool) {
		b := make([]byte, 1<<20)
		b = b[:runtime.Stack(b, true)]
		return string(b), bytes.Contains(b, []byte("sdk/go.(*")) || bytes.Contains(b, []byte("os/exec."))
	}
	check := func(what string) {
		t.Helper()
		if l := left(); len(l) > 0 {
			t.Errorf("after %s there is still %q", what, l)
		}
		for range 50 { // a goroutine may need a moment for its last line
			if _, b := busy(); !b {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		stacks, _ := busy()
		t.Errorf("after %s there are still goroutines:\n%s", what, stacks)
	}
	s := fakeSession(t, "greedy", Options{Stdin: Pipe})
	if _, b := busy(); !b || len(left()) != 1 {
		t.Fatalf("this test would not see what stays: %v %q", b, left())
	}
	go s.Stdin.Write(make([]byte, 5<<20))
	s.Detach()
	check("Detach with waiting input")

	s = fakeSession(t, "flood", Options{Stdout: Pipe})
	s.Next(t.Context())
	s.Detach()
	check("Detach with unread output")

	s = fakeSession(t, "stays", Options{})
	if end, err := s.Wait(t.Context()); err != nil || !end.Success() {
		t.Fatal(end, err)
	}
	check("Wait for a hop that does not go")

	fakeMachine(t, "echo").Run(t.Context(), nil, Options{Stdin: strings.NewReader("hi")})
	fakeMachine(t, "crash").Run(t.Context(), nil, Options{})
	fakeMachine(t, "crash").Info(t.Context())
	check("Run, a crash and a failed request")

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	fakeMachine(t, "deaf").Info(ctx)
	check("the end of a context")

	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	fakeMachine(t, "deaf").Run(ctx, nil, Options{})
	check("Run with the end of a context")
}

func TestWatchLines(t *testing.T) {
	t.Parallel()
	var got []string
	var last error
	for n, err := range fakeMachine(t, "watch").hop.Watch(t.Context()) {
		if last = err; err == nil {
			got = append(got, n.Machine+" "+n.Type)
		}
		if n.Type == "approval" && n.Approval.Expires.Hour() != 14 {
			t.Error(n.Approval)
		}
	}
	wantCode(t, last, CodeNoAccess, "all are gone")
	if want := []string{"box state", "box link", "pi error", "box approval"}; !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestLeavingAWatch(t *testing.T) {
	t.Parallel()
	h := fakeMachine(t, "watching").hop
	soon(t, "leaving", func() {
		for _, err := range h.Watch(t.Context()) {
			if err != nil {
				t.Error(err)
			}
			break
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var last error
		for _, err := range h.Watch(ctx) {
			cancel()
			last = err
		}
		if last != context.Canceled {
			t.Error(last)
		}
	})
}

func TestChosenMachine(t *testing.T) {
	t.Parallel()
	m := fakeMachine(t, "chosen").hop.Machine("@any")
	s, err := m.Start(t.Context(), []string{"x"}, Options{})
	if err != nil || s.Machine != "pi" {
		t.Fatal(s, err)
	}
	if _, err := s.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
}
