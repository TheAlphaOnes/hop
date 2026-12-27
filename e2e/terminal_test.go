//go:build linux || darwin

package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
)

// quietShell is an interactive shell that keeps no history. In a rig with full
// rights, the home folder is that of whoever runs the test.
var quietShell = []string{"env", "HISTFILE=/dev/null", "/bin/sh"}

// window is a terminal on the side of the test, with hop in it.
type window struct {
	t    *testing.T
	cmd  *exec.Cmd
	tty  *os.File
	mu   sync.Mutex
	all  []byte
	read int // what expect has passed
	gone chan struct{}
}

func (r *rig) window(args ...string) *window {
	r.t.Helper()
	cmd := exec.Command(r.bin, append([]string{"--home", r.agent}, args...)...)
	cmd.Env = append(os.Environ(), "TERM=xterm-test")
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 100})
	if err != nil {
		r.t.Fatal(err)
	}
	w := &window{t: r.t, cmd: cmd, tty: tty, gone: make(chan struct{})}
	go func() {
		defer close(w.gone)
		b := make([]byte, 32<<10)
		for {
			n, err := tty.Read(b)
			w.mu.Lock()
			w.all = append(w.all, b[:n]...)
			w.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	r.t.Cleanup(func() { cmd.Process.Kill(); tty.Close() })
	return w
}

func (w *window) has(want string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	i := bytes.Index(w.all[w.read:], []byte(want))
	if i < 0 {
		return false
	}
	w.read += i + len(want)
	return true
}

func (w *window) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.all)
}

// expect waits for what comes after the last thing that was expected.
func (w *window) expect(want string) {
	w.t.Helper()
	for range 600 {
		if w.has(want) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	text := w.text()
	w.t.Fatalf("never saw %q in:\n%q", want, text[max(0, len(text)-3000):])
}

func (w *window) send(text string) {
	w.t.Helper()
	if _, err := w.tty.Write([]byte(text)); err != nil {
		w.t.Fatal(err)
	}
}

// exit waits for the end of hop.
func (w *window) exit() int {
	w.t.Helper()
	ended := make(chan struct{})
	go func() { w.cmd.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		w.t.Fatalf("hop did not end:\n%q", w.text())
	}
	select {
	case <-w.gone: // all that it wrote
	case <-time.After(time.Second):
	}
	return w.cmd.ProcessState.ExitCode()
}

// use does in a shell what people do in a terminal.
func (w *window) use() {
	w.t.Helper()
	w.send("tty; echo T=$TERM\r")
	w.expect("\n/dev/")
	w.expect("T=xterm-test")
	w.send("stty size\r")
	w.expect("30 100")
	if err := pty.Setsize(w.tty, &pty.Winsize{Rows: 40, Cols: 120}); err != nil {
		w.t.Fatal(err)
	}
	for tries := 0; ; tries++ { // the new size is on its way
		w.send("stty size\r")
		time.Sleep(200 * time.Millisecond)
		if w.has("40 120") {
			break
		}
		if tries > 50 {
			w.t.Fatalf("the size did not change:\n%q", w.text())
		}
	}
	w.send("sleep 100\r")
	time.Sleep(time.Second)
	w.send("\x03")
	time.Sleep(300 * time.Millisecond)
	w.send("echo ok$((1+1))\r")
	w.expect("ok2")
	w.send("exit 7\r")
	if code := w.exit(); code != 7 {
		w.t.Fatalf("exit code %d:\n%q", code, w.text())
	}
}

// The end of a program that runs alone: ctrl+c, and all that it wrote.
func (r *rig) quickTerminals() {
	r.t.Helper()
	w := r.window("terminal", "box", "--", "/bin/sh", "-c", "trap 'echo saved; exit 9' INT; echo ready; while true; do sleep 0.1; done")
	w.expect("ready")
	w.send("\x03")
	w.expect("saved")
	if code := w.exit(); code != 9 {
		r.t.Fatalf("exit code %d:\n%q", code, w.text())
	}
	w = r.window("terminal", "box", "--", "sleep", "100")
	time.Sleep(2 * time.Second)
	w.send("\x03")
	if code := w.exit(); code != 130 {
		r.t.Fatalf("exit code %d:\n%q", code, w.text())
	}
	for range 20 {
		out := r.ok(r.agent, "exec", "--tty", "box", "--", "/bin/sh", "-c", "seq 3000; echo the end")
		if !strings.HasPrefix(out, "1\r\n2\r\n") || !strings.HasSuffix(out, "3000\r\nthe end\r\n") {
			r.t.Fatalf("%d bytes: %q", len(out), out[max(0, len(out)-200):])
		}
	}
}

func TestTerminal(t *testing.T) {
	r := fullRig(t)
	w := r.window(append([]string{"terminal", "box", "--"}, quietShell...)...)
	w.use()
	r.quickTerminals()
	if out := r.ok(r.agent, "jobs", "--json"); !strings.Contains(out, `"terminal": true`) {
		t.Fatal(out)
	}
}

func TestTerminalInTheSandbox(t *testing.T) {
	r := paired(t)
	if sandbox.Kind() == sandbox.Builtin {
		r.fails("has no terminals", r.agent, "exec", "--tty", "box", "--", "true")
		return
	}
	w := r.window("terminal", "box") // the machine chooses the shell
	w.send("cat '" + r.secret + "' || echo no$((1+1))\r")
	w.expect("no2")
	if strings.Contains(w.text(), "TOPSECRET") {
		t.Fatal(w.text())
	}
	w.use()
	r.quickTerminals()
}

// The shell of the user, with a home of its own so that no file of a person counts.
func TestTerminalHasTheLoginShell(t *testing.T) {
	r := newRigVia(t, true)
	home := filepath.Join(r.dir, "person")
	os.Mkdir(home, 0o700)
	for _, f := range []string{".zprofile", ".profile"} {
		os.WriteFile(filepath.Join(home, f), []byte("echo the profile of the user\n"), 0o600)
	}
	r.server.Process.Kill()
	r.server.Wait()
	r.server = exec.Command(r.bin, "--home", r.target, "serve")
	r.server.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "SHELL=/no/such/shell"}
	if err := r.server.Start(); err != nil {
		t.Fatal(err)
	}
	r.reachable()
	r.ok(r.agent, "add", r.share("--mode", "full"))
	os.WriteFile(filepath.Join(home, ".zshrc"), nil, 0o600) // or zsh asks to make one
	w := r.window("terminal", "box")
	w.expect("the profile of the user") // only a login shell reads it
	w.send("echo n$((2+3)); pwd\r")
	w.expect("n5")
	w.expect(r.ws)
	w.send("exit\r")
	if code := w.exit(); code != 0 {
		t.Fatalf("exit code %d:\n%q", code, w.text())
	}
	if log := r.ok(r.target, "log"); !strings.Contains(log, "[terminal] the shell") {
		t.Fatal(log)
	}
}

func TestTerminalGoesOn(t *testing.T) {
	r := fullRig(t)
	c := newCutter(t, r.port)
	r.through(c)
	w := r.window(append([]string{"terminal", "box", "--"}, quietShell...)...)
	w.send("X=41; echo set$((1+1))\r")
	w.expect("set2")
	c.cut()
	w.expect("was lost")
	w.expect("connected again")
	w.send("echo a$((X+1))\r")
	w.expect("a42")

	w.cmd.Process.Kill() // as when the window is closed
	w.cmd.Wait()
	var jobs []struct {
		ID, State string
		Terminal  bool
	}
	running := func() string {
		t.Helper()
		if err := json.Unmarshal([]byte(r.ok(r.agent, "jobs", "--json")), &jobs); err != nil {
			t.Fatal(err)
		}
		if len(jobs) != 1 || jobs[0].State != "running" || !jobs[0].Terminal {
			t.Fatalf("%+v", jobs)
		}
		return jobs[0].ID
	}
	job := running()
	w = r.window("terminal", "--attach", job, "box")
	w.expect("a42") // what was there
	w.send("echo b$((X+2))\r")
	w.expect("b43")

	other := r.window("terminal", "--attach", job, "box") // the newest window has it
	w.expect("opened somewhere else")
	if code := w.exit(); code == 0 {
		t.Fatalf("it ended well:\n%q", w.text())
	}
	w = other
	w.expect("b43")

	w.send("\r~.")
	w.expect("hop terminal --attach " + job + " box")
	if code := w.exit(); code != 0 {
		t.Fatalf("exit code %d:\n%q", code, w.text())
	}
	running()
	w = r.window("terminal", "--attach", job, "box")
	w.send("echo c$((X+3))\r")
	w.expect("c44")
	w.send("exit 3\r")
	if code := w.exit(); code != 3 {
		t.Fatalf("exit code %d:\n%q", code, w.text())
	}
	plain := strings.TrimSpace(r.ok(r.agent, "start", "box", "sleep 20"))
	r.window("terminal", "--attach", plain, "box").expect("has no terminal")

	w = r.window(append([]string{"terminal", "box", "--"}, quietShell...)...) // hop stop ends one too
	w.send("echo up$((1+1))\r")
	w.expect("up2")
	if err := json.Unmarshal([]byte(r.ok(r.agent, "jobs", "--json")), &jobs); err != nil {
		t.Fatal(err)
	}
	r.ok(r.agent, "stop", "box", jobs[0].ID)
	w.expect("stopped")
	w.exit()
}

func TestTerminalTakesALargePaste(t *testing.T) {
	r := fullRig(t)
	data := make([]byte, 1<<20)
	random := rand.New(rand.NewSource(1))
	for i := range data {
		if data[i] = byte(random.Intn(256)); data[i] == '~' { // ~. would leave
			data[i] = '-'
		}
	}
	w := r.window("terminal", "box", "--", "/bin/sh", "-c", "stty raw -echo; echo ready; head -c 1048576 > big; echo done")
	w.expect("ready")
	w.send(string(data))
	w.expect("done")
	if got, err := os.ReadFile(filepath.Join(r.ws, "big")); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("got %d bytes, %v", len(got), err)
	}
}

// api gives hop api the lines, and waits until the answer has the last one.
func (r *rig) api(lines ...any) string {
	r.t.Helper()
	cmd := exec.Command(r.bin, "--home", r.agent, "api")
	in, err := cmd.StdinPipe()
	if err != nil {
		r.t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	e := json.NewEncoder(in)
	for i, line := range lines {
		if i > 0 {
			time.Sleep(time.Second)
		}
		e.Encode(line)
	}
	timer := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	defer timer.Stop()
	if err := cmd.Wait(); err != nil {
		r.t.Fatalf("%v: %s", err, out.String())
	}
	return out.String()
}

func TestTerminalForPrograms(t *testing.T) {
	r := fullRig(t)
	r.fails("needs a terminal here; for scripts and harnesses use `hop run` or `hop exec`", r.agent, "terminal", "box")
	start := func(cols, rows int, name string, command ...string) map[string]any {
		return map[string]any{"v": 1, "op": "start", "machine": "box", "command": command, "keep": 30,
			"terminal": map[string]any{"cols": cols, "rows": rows, "name": name}}
	}
	for _, bad := range []map[string]any{
		start(0, 24, "xterm", "true"), start(80, 1001, "xterm", "true"), start(-1, -1, "xterm", "true"), start(65616, 24, "xterm", "true"),
		start(80, 24, "", "true"), start(80, 24, "a b", "true"), start(80, 24, "../x", "true"), start(80, 24, strings.Repeat("x", 65), "true"),
	} {
		if out := r.api(bad); !strings.Contains(out, `"code":"bad_request"`) {
			t.Errorf("%v: %s", bad["terminal"], out)
		}
	}
	if out := r.api(start(80, 24, "xterm", "sleep", "10"), map[string]any{"size": map[string]int{"cols": 5000, "rows": 1}}); !strings.Contains(out, `"code":"bad_request"`) {
		t.Error(out)
	}
	out := r.api(start(80, 24, "xterm", "/bin/sh", "-c", "trap 'stty size; exit 3' INT; while true; do sleep 0.1; done"),
		map[string]any{"size": map[string]int{"cols": 33, "rows": 44}}, map[string]any{"signal": "interrupt"})
	var seen []byte
	var end *proto.End
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var f proto.Frame
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatal(line)
		}
		seen, end = append(seen, f.Out...), f.End
	}
	if !strings.Contains(out, `"terminal":true`) || !strings.Contains(string(seen), "44 33") || end == nil || end.Code != 3 {
		t.Fatalf("%s\n%q %s", out, seen, base64.StdEncoding.EncodeToString(seen))
	}
}

// A yes for a command is not one for the same command in a terminal.
func TestApprovalOfATerminal(t *testing.T) {
	r := paired(t)
	r.ok(r.target, "mode", "host")
	allow := func() {
		t.Helper()
		r.change(func(s *machine.State) {
			for id, a := range s.Approvals {
				a.Approved = true
				s.Approvals[id] = a
			}
		})
	}
	plain := []string{"exec", "--host", "box", "--", "cat", r.secret}
	terminal := []string{"exec", "--host", "--tty", "box", "--", "cat", r.secret}
	for i, way := range [][2][]string{{plain, terminal}, {terminal, plain}} {
		r.fails("needs approval", r.agent, way[0]...)
		allow()
		r.fails("needs approval", r.agent, way[1]...)
		// The owner sees which of the two is asked for.
		if out := r.ok(r.target, "approve"); strings.Contains(out, "in a terminal") != (i == 0) {
			t.Fatal(out)
		}
		if out := r.ok(r.agent, way[0]...); !strings.Contains(out, "TOPSECRET") {
			t.Fatal(out)
		}
		r.change(func(s *machine.State) { clear(s.Approvals) })
	}
}

func TestAttachShowsTheEnd(t *testing.T) {
	r := fullRig(t)
	r.window(append([]string{"terminal", "box", "--"}, "sh", "-c", "echo first; seq 1 60000; echo last; sleep 30")...).expect("last")
	var jobs []struct{ ID string }
	if err := json.Unmarshal([]byte(r.ok(r.agent, "jobs", "--json")), &jobs); err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}
	w := r.window("terminal", "--attach", jobs[0].ID, "box")
	w.expect("last")
	if text := w.text(); strings.Contains(text, "first") || !strings.Contains(text, "59999") || len(text) > 200<<10 {
		t.Fatalf("%d bytes, from %q", len(text), text[:min(len(text), 200)])
	}
}
