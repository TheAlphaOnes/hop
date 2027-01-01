//go:build linux || darwin

package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TheAlphaOnes/hop/internal/machine"
)

func TestPairing(t *testing.T) {
	r := newRig(t)
	code := r.share()
	r.fails("copy it again", r.agent, "add", code[:len(code)-6])
	r.ok(r.agent, "add", code)
	r.fails("doesn't accept", r.agent, "add", "--name", "again", code) // used once already
	keys, _ := os.ReadFile(r.authorized)
	if r.direct {
		if string(keys) != "# my own line\n" {
			t.Fatalf("a direct connection changed the keys of SSH:\n%s", keys)
		}
	} else if !strings.HasPrefix(string(keys), "# my own line\n") || strings.Contains(string(keys), "hop-pair-") || strings.Count(string(keys), "hop-peer-") != 1 {
		t.Fatalf("authorized_keys:\n%s", keys)
	}

	t.Run("key opens only the gate", func(t *testing.T) {
		if r.direct {
			t.Skip("only for SSH")
		}
		u, _ := user.Current()
		cmd := exec.Command("ssh", "-F", "/dev/null", "-i", filepath.Join(r.agent, "keys", "box"), "-p", r.port, "-l", u.Username,
			"-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "127.0.0.1", "cat "+r.secret)
		cmd.Stdin = strings.NewReader("cat " + r.secret + "\n")
		out, _ := cmd.CombinedOutput()
		if strings.Contains(string(out), "TOPSECRET") || !strings.Contains(string(out), "bad_request") {
			t.Fatalf("%s", out)
		}
	})
	t.Run("fake machine", func(t *testing.T) {
		f := filepath.Join(r.agent, "keys", "box.host")
		good, _ := os.ReadFile(f)
		defer os.WriteFile(f, good, 0o600)
		_, key, err := newKey()
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(f, []byte("hop-box "+key+"\n"), 0o600)
		r.fails("another key", r.agent, "run", "box", "echo hi")
	})
	t.Run("read-only", func(t *testing.T) {
		r.ok(r.target, "mode", "read-only")
		r.fails("read-only", r.agent, "run", "box", "echo hi")
		if out := r.ok(r.agent, "info", "box"); !strings.Contains(out, "mode: read-only") {
			t.Fatal(out)
		}
	})
	r.ok(r.agent, "remove", "box")
	if keys, _ = os.ReadFile(r.authorized); string(keys) != "# my own line\n" {
		t.Fatalf("authorized_keys after remove:\n%s", keys)
	}
	if log := r.ok(r.target, "log"); !strings.Contains(log, `"pair"`) || !strings.Contains(log, `"unpair"`) {
		t.Fatal(log)
	}
	code = r.share()
	r.change(func(s *machine.State) {
		for id := range s.Pairs {
			s.Pairs[id] = time.Now().Add(-time.Minute)
		}
	})
	r.fails("expired", r.agent, "add", code)
}

func TestSandbox(t *testing.T) {
	r := paired(t)
	if out := r.ok(r.agent, "run", "box", "echo hi > a.txt && cat a.txt && pwd"); !strings.Contains(out, "hi\n") || !strings.Contains(out, r.ws) {
		t.Fatal(out)
	}
	out, err := r.hop(r.agent, "run", "box", "echo oops >&2; exit 7")
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 7 || !strings.Contains(out, "oops") {
		t.Fatal(err, out)
	}
	home, _ := os.UserHomeDir()
	for name, c := range map[string]string{
		"read secret": "cat '" + r.secret + "'",
		"stat secret": "stat '" + r.secret + "'",
		"read home":   "ls '" + home + "'",
		"read link":   "ln -sf '" + r.secret + "' l; cat l",
		"own mode":    "'" + r.bin + "' --home '" + r.target + "' mode host",
		"hop's files": "cat '" + filepath.Join(r.target, "machine.json") + "'",
	} {
		if out, err := r.hop(r.agent, "run", "box", c); err == nil || strings.Contains(out, "TOPSECRET") {
			t.Errorf("%s got through: %s", name, out)
		}
	}
	// Judged by what changed: on Linux a write can land in a private /tmp.
	keys, _ := os.ReadFile(r.authorized)
	r.hop(r.agent, "run", "box", "echo x > '"+r.secret+"'; echo x >> '"+r.authorized+"'; touch '"+r.dir+"/planted' '"+home+"/hop-planted'")
	if b, _ := os.ReadFile(r.secret); string(b) != "TOPSECRET" {
		t.Error("the secret was changed")
	}
	if b, _ := os.ReadFile(r.authorized); !bytes.Equal(b, keys) {
		t.Error("the keys were changed")
	}
	for _, p := range []string{r.dir + "/planted", home + "/hop-planted"} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s was planted", p)
		}
	}
	if _, err := r.hop(r.agent, "run", "box", "echo x > /planted"); err == nil {
		t.Error("a write that is lost must fail")
	}
	r.fails("can't begin with a dash", r.agent, "exec", "box", "--", "--", "-p")
	r.fails("can't be set", r.agent, "run", "--env", "LD_PRELOAD=x", "box", "true")
	r.fails("there is no folder", r.agent, "run", "--dir", "..", "box", "true")
	r.fails("outside the sandbox are off", r.agent, "run", "--host", "box", "echo hi")

	// A server that surely answers, so a failure means the sandbox.
	net := "exec 3<>/dev/tcp/127.0.0.1/" + r.port + " && head -c 4 <&3"
	if r.direct { // hop says nothing to strangers
		net = "exec 3<>/dev/tcp/127.0.0.1/" + r.port + " && echo SSH-"
	}
	if out, err := r.hop(r.agent, "run", "box", `bash -c "`+net+`"`); err == nil || strings.Contains(out, "SSH-") {
		t.Errorf("network got through: %s", out)
	}
	r.ok(r.target, "mode", "--network")
	if out := r.ok(r.agent, "run", "box", `bash -c "`+net+`"`); !strings.Contains(out, "SSH-") {
		t.Errorf("network should work when it is on: %s", out)
	}
	if out := r.ok(r.agent, "run", "--env", "MY=a b'c", "box", `echo "$MY"`); out != "a b'c\n" {
		t.Error(out)
	}
	if log := r.ok(r.target, "log"); !strings.Contains(log, "exit 7") || !strings.Contains(log, "MY") || strings.Contains(log, "a b'c") {
		t.Fatal(log)
	}
}

func (r *rig) ticks(want bool) {
	r.t.Helper()
	time.Sleep(700 * time.Millisecond)
	a, err := os.ReadFile(filepath.Join(r.ws, "tick"))
	time.Sleep(time.Second)
	b, _ := os.ReadFile(filepath.Join(r.ws, "tick"))
	if err != nil || (string(a) != string(b)) != want {
		r.t.Fatalf("ticks should be %t: %v %q %q", want, err, a, b)
	}
}

// stillWithin waits until the ticker has stopped.
func (r *rig) stillWithin(limit time.Duration) {
	r.t.Helper()
	path := filepath.Join(r.ws, "tick")
	last, changed, start := "", time.Now(), time.Now()
	for time.Since(start) < limit {
		if b, _ := os.ReadFile(path); string(b) != last {
			last, changed = string(b), time.Now()
		} else if time.Since(changed) > 700*time.Millisecond {
			r.t.Logf("it stopped after %v", changed.Sub(start).Round(100*time.Millisecond))
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.t.Fatalf("it still runs after %v", limit)
}

const ticker = "n=0; while true; do n=$((n+1)); echo $n > tick; sleep 0.1; done"

func (r *rig) waitFile(name string) {
	r.t.Helper()
	for range 200 {
		if _, err := os.Stat(filepath.Join(r.ws, name)); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.t.Fatalf("%s did not appear", name)
}

func TestWorkStopsWithTheClient(t *testing.T) {
	r := paired(t)
	r.fails("took longer than", r.agent, "run", "--timeout", "1s", "box", "sleep 30")
	for _, way := range []struct {
		signal syscall.Signal
		args   []string
	}{
		{syscall.SIGTERM, nil},
		{syscall.SIGHUP, nil}, // its terminal was closed
		{syscall.SIGKILL, []string{"--keep", "0"}},
	} {
		cmd := exec.Command(r.bin, append(append([]string{"--home", r.agent, "run"}, way.args...), "box", ticker)...)
		cmd.Start()
		r.waitFile("tick")
		r.ticks(true)
		cmd.Process.Signal(way.signal)
		cmd.Wait()
		if way.signal == syscall.SIGKILL && r.direct && mayUseQUIC() {
			r.stillWithin(25 * time.Second) // over UDP, only silence tells that it is gone
		}
		time.Sleep(time.Second)
		r.ticks(false)
	}
}

// What a command leaves in another process group must end with it.
func TestNothingIsLeftBehind(t *testing.T) {
	r := paired(t)
	if _, err := exec.LookPath("python3"); err != nil && runtime.GOOS != "darwin" {
		t.Skip("no python3")
	}
	script := "import os,time\nif os.fork()==0:\n os.setsid()\n if os.fork()==0:\n  n=0\n  while True:\n   n+=1; open('tick','w').write(str(n)); time.sleep(0.1)\n os._exit(0)\ntime.sleep(1)\n"
	os.WriteFile(filepath.Join(r.ws, "d.py"), []byte(script), 0o600)
	r.ok(r.agent, "run", "box", "python3 d.py")
	r.ticks(false)
}

func TestApproval(t *testing.T) {
	r := paired(t)
	r.ok(r.target, "mode", "host")
	c := "cat '" + r.secret + "'"
	r.fails("needs approval", r.agent, "run", "--host", "box", c)
	id := regexp.MustCompile(`[0-9a-f]{8}`).FindString(r.ok(r.target, "approve"))
	r.fails("in a terminal", r.target, "approve", id)
	r.change(func(s *machine.State) { a := s.Approvals[id]; a.Approved = true; s.Approvals[id] = a })
	r.fails("needs approval", r.agent, "run", "--host", "box", c+" ")                        // another command
	r.fails("needs approval", r.agent, "exec", "--host", "box", "--", "/bin/sh", "-c", c)    // it could get input
	r.fails("needs approval", r.agent, "run", "--host", "--dir", r.ws, "box", c)             // in another folder
	r.fails("can't get variables", r.agent, "run", "--host", "--env", "PATH=/tmp", "box", c) // another meaning
	if out := r.ok(r.agent, "run", "--host", "box", c); !strings.Contains(out, "TOPSECRET") {
		t.Fatal(out)
	}
	r.fails("needs approval", r.agent, "run", "--host", "box", c) // only once
}

func TestTakingRightsAway(t *testing.T) {
	r := paired(t)
	job := strings.TrimSpace(r.ok(r.agent, "start", "box", ticker))
	r.waitFile("tick")
	r.ticks(true)
	if out := r.ok(r.target, "running"); !strings.Contains(out, job) {
		t.Fatal(out)
	}
	r.ok(r.target, "mode", "read-only")
	r.ticks(false)

	r.ok(r.target, "mode", "sandbox")
	r.ok(r.agent, "start", "box", ticker)
	r.ticks(true)
	id := regexp.MustCompile(`[0-9a-f]{8}`).FindString(r.ok(r.target, "peers"))
	r.ok(r.target, "revoke", id)
	r.ticks(false)
	r.fails("doesn't accept", r.agent, "run", "box", "echo hi")
}

func TestLimits(t *testing.T) {
	r := paired(t)
	if out := r.ok(r.target, "mode"); !strings.Contains(out, "limits: 90% memory for each") {
		t.Fatal(out)
	}
	r.ok(r.target, "mode", "--max-sessions", "1", "--max-output-mb", "1")
	job := strings.TrimSpace(r.ok(r.agent, "start", "box", "sleep 30"))
	r.fails("that is the limit", r.agent, "start", "box", "sleep 30")
	r.ok(r.agent, "stop", "box", job)
	if out := r.ok(r.agent, "jobs", "box"); !strings.Contains(out, "stopped") {
		t.Fatal(out)
	}
	r.fails("more than 1 MB", r.agent, "run", "box", "yes")
}

func TestMCP(t *testing.T) {
	r := paired(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cl := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	s, err := cl.Connect(ctx, &mcp.CommandTransport{Command: exec.Command(r.bin, "--home", r.agent, "mcp")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	use := func(name string, args map[string]any) (string, bool) {
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(name, err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	want := func(text string, bad bool, name string, args map[string]any) {
		t.Helper()
		if got, isErr := use(name, args); isErr != bad || !strings.Contains(got, text) {
			t.Errorf("%s %v: %v %q", name, args, isErr, got)
		}
	}
	want("box", false, "list_machines", map[string]any{})
	want("mode: sandbox", false, "machine_info", map[string]any{"machine": "box"})
	want("done", false, "write_file", map[string]any{"machine": "box", "path": "sub/n.txt", "content": "from mcp"})
	want("from mcp", false, "read_file", map[string]any{"machine": "box", "path": "sub/n.txt"})
	want("n.txt", false, "list_files", map[string]any{"machine": "box", "path": "sub"})
	os.Symlink(r.secret, filepath.Join(r.ws, "link"))
	want("escapes", true, "read_file", map[string]any{"machine": "box", "path": "link"})
	want("escapes", true, "read_file", map[string]any{"machine": "box", "path": "../secret.txt"})
	os.Symlink(r.target, filepath.Join(r.ws, "out"))
	for _, path := range []string{"out", "out/", "out/.", "out//", "sub/../out/"} {
		want("escapes", true, "list_files", map[string]any{"machine": "box", "path": path})
	}
	want("exit code: 3", false, "run_command", map[string]any{"machine": "box", "command": "exit 3"})
	want("left out", false, "run_command", map[string]any{"machine": "box", "command": "yes | head -c 500000"})
	text, _ := use("start_job", map[string]any{"machine": "box", "command": "echo one; sleep 1; echo two; sleep 30"})
	job := regexp.MustCompile(`[0-9a-f]{16}`).FindString(text)
	time.Sleep(2 * time.Second)
	want("two", false, "job_output", map[string]any{"machine": "box", "job": job})
	want("running", false, "list_jobs", map[string]any{"machine": "box"})
	want("stopped", false, "stop_job", map[string]any{"machine": "box", "job": job})
	want("ended, stopped", false, "job_output", map[string]any{"machine": "box", "job": job})
}
