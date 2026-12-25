package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type rig struct {
	t                        *testing.T
	bin, agent, target, ws   string
	secret, authorized, port string
}

func (r *rig) hop(home string, args ...string) (string, error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, r.bin, append([]string{"--home", home}, args...)...).CombinedOutput()
	return string(out), err
}

func (r *rig) ok(home string, args ...string) string {
	r.t.Helper()
	out, err := r.hop(home, args...)
	if err != nil {
		r.t.Fatalf("hop %v: %v\n%s", args, err, out)
	}
	return out
}

func (r *rig) fails(want, home string, args ...string) {
	r.t.Helper()
	out, err := r.hop(home, args...)
	if err == nil || !strings.Contains(out, want) {
		r.t.Fatalf("hop %v: want failure with %q, got %v\n%s", args, want, err, out)
	}
}

func (r *rig) share() string {
	r.t.Helper()
	out := r.ok(r.target, "share", "--address", "127.0.0.1", "--port", r.port, "--name", "box", "--dir", r.ws, "--authorized-keys", r.authorized)
	return regexp.MustCompile(`hop_[\w-]+`).FindString(out)
}

// newRig starts a private SSH server, so the settings of this computer stay
// as they are.
func newRig(t *testing.T) *rig {
	sshd, err := exec.LookPath("/usr/sbin/sshd")
	if err != nil {
		t.Skip("no sshd")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := func(s string) string { return filepath.Join(dir, s) }
	r := &rig{t: t, bin: p("bin/hop"), agent: p("agent home"), target: p("target home"), ws: p("work space"), secret: p("secret.txt"), authorized: p("authorized_keys")}
	if out, err := exec.Command("go", "build", "-o", r.bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	os.WriteFile(r.secret, []byte("TOPSECRET"), 0o600)
	os.WriteFile(r.authorized, []byte("# my own line\n"), 0o600)
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", p("hostkey")).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r.port = fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	conf := fmt.Sprintf("ListenAddress 127.0.0.1\nPort %s\nHostKey %s\nAuthorizedKeysFile %s\nPidFile none\nStrictModes no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\n", r.port, p("hostkey"), r.authorized)
	os.WriteFile(p("sshd_config"), []byte(conf), 0o600)
	logFile, _ := os.Create(p("sshd.log"))
	srv := exec.Command(sshd, "-D", "-e", "-f", p("sshd_config"))
	srv.Stderr = logFile
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Process.Kill()
		srv.Wait()
		if t.Failed() {
			b, _ := os.ReadFile(p("sshd.log"))
			t.Logf("sshd:\n%s", b)
		}
	})
	for i := 0; i < 50; i++ {
		if c, err := net.Dial("tcp", "127.0.0.1:"+r.port); err == nil {
			c.Close()
			return r
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("sshd did not start")
	return nil
}

func TestEndToEnd(t *testing.T) {
	r := newRig(t)

	// Pairing
	code := r.share()
	r.fails("damaged or cut off", r.agent, "add", code[:len(code)-6])
	r.ok(r.agent, "add", code)
	r.fails("can't talk to", r.agent, "add", "--name", "again", code) // used once already
	keys, _ := os.ReadFile(r.authorized)
	if !strings.HasPrefix(string(keys), "# my own line\n") || strings.Contains(string(keys), "hop-pair-") || strings.Count(string(keys), "hop-peer-") != 1 {
		t.Fatalf("authorized_keys:\n%s", keys)
	}

	t.Run("key opens only the gate", func(t *testing.T) {
		u, _ := user.Current()
		cmd := exec.Command("ssh", "-F", "/dev/null", "-i", filepath.Join(r.agent, "keys", "box"), "-p", r.port, "-l", u.Username,
			"-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "127.0.0.1", "cat "+r.secret)
		out, _ := cmd.CombinedOutput()
		if strings.Contains(string(out), "TOPSECRET") || !strings.Contains(string(out), "only works with hop") {
			t.Fatalf("%s", out)
		}
	})

	// A changed machine key must stop the connection.
	t.Run("fake machine", func(t *testing.T) {
		f := filepath.Join(r.agent, "keys", "box.host")
		good, _ := os.ReadFile(f)
		defer os.WriteFile(f, good, 0o600)
		_, key, _ := genKey()
		os.WriteFile(f, []byte("hop-box "+key+"\n"), 0o600)
		r.fails("can't talk to box", r.agent, "run", "box", "echo hi")
	})

	r.ok(r.target, "mode", "read-only")
	r.fails("read-only", r.agent, "run", "box", "echo hi")
	if out := r.ok(r.agent, "info", "box"); !strings.Contains(out, "mode: read-only") {
		t.Fatal(out)
	}
	r.ok(r.target, "mode", "sandbox")

	t.Run("sandbox", func(t *testing.T) {
		if err := sandboxReady(); err != nil {
			t.Skip(err)
		}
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
			"read home":   "ls '" + home + "'",
			"read link":   "ln -sf '" + r.secret + "' l; cat l",
			"write":       "echo x > '" + r.secret + "'",
			"own mode":    "'" + r.bin + "' --home '" + r.target + "' mode host",
			"keys":        "echo x >> '" + r.authorized + "'",
		} {
			if out, err := r.hop(r.agent, "run", "box", c); err == nil || strings.Contains(out, "TOPSECRET") {
				t.Errorf("%s got through: %s", name, out)
			}
		}
		if b, _ := os.ReadFile(r.secret); string(b) != "TOPSECRET" {
			t.Error("the secret was changed")
		}
		// A server that surely answers, so a failure means the sandbox.
		net := "exec 3<>/dev/tcp/127.0.0.1/" + r.port + " && head -c 4 <&3"
		if out, err := r.hop(r.agent, "run", "box", `bash -c "`+net+`"`); err == nil || strings.Contains(out, "SSH-") {
			t.Errorf("network got through: %s", out)
		}
		r.ok(r.target, "mode", "--network")
		if out := r.ok(r.agent, "run", "box", `bash -c "`+net+`"`); !strings.Contains(out, "SSH-") {
			t.Errorf("network should work when it is on: %s", out)
		}
		r.ok(r.target, "mode", "--network=false")
		r.fails("outside the sandbox are off", r.agent, "run", "--host", "box", "echo hi")
	})

	t.Run("work stops with the client", func(t *testing.T) {
		if err := sandboxReady(); err != nil {
			t.Skip(err)
		}
		r.fails("took longer than", r.agent, "run", "--timeout", "2s", "box", "sleep 30")
		cmd := exec.Command(r.bin, "--home", r.agent, "run", "box", "while true; do date +%s%N > tick; sleep 0.2; done")
		cmd.Start()
		time.Sleep(3 * time.Second)
		cmd.Process.Kill()
		cmd.Wait()
		time.Sleep(4 * time.Second)
		a, err := os.ReadFile(filepath.Join(r.ws, "tick"))
		time.Sleep(time.Second)
		b, _ := os.ReadFile(filepath.Join(r.ws, "tick"))
		if err != nil || string(a) != string(b) {
			t.Fatalf("still running: %v %q %q", err, a, b)
		}
	})

	t.Run("host mode needs the owner", func(t *testing.T) {
		if err := sandboxReady(); err != nil {
			t.Skip(err)
		}
		r.ok(r.target, "mode", "host")
		c := "cat '" + r.secret + "'"
		r.fails("needs approval", r.agent, "run", "--host", "box", c)
		id := regexp.MustCompile(`[0-9a-f]{8}`).FindString(r.ok(r.target, "approve"))
		r.fails("in a terminal", r.target, "approve", id)
		hopHome = r.target
		if err := updateState(func(s *State) error { a := s.Approvals[id]; a.Approved = true; s.Approvals[id] = a; return nil }); err != nil {
			t.Fatal(err)
		}
		r.fails("needs approval", r.agent, "run", "--host", "box", c+" ") // a different command
		if out := r.ok(r.agent, "run", "--host", "box", c); !strings.Contains(out, "TOPSECRET") {
			t.Fatal(out)
		}
		r.fails("needs approval", r.agent, "run", "--host", "box", c) // only once
		r.ok(r.target, "mode", "sandbox")
	})

	t.Run("mcp", func(t *testing.T) {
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
		want("done", false, "write_file", map[string]any{"machine": "box", "path": "sub/n.txt", "content": "from mcp"})
		want("from mcp", false, "read_file", map[string]any{"machine": "box", "path": "sub/n.txt"})
		want("n.txt", false, "list_files", map[string]any{"machine": "box", "path": "sub"})
		os.Remove(filepath.Join(r.ws, "link"))
		os.Symlink(r.secret, filepath.Join(r.ws, "link"))
		want("escapes", true, "read_file", map[string]any{"machine": "box", "path": "link"})
		want("escapes", true, "read_file", map[string]any{"machine": "box", "path": "../secret.txt"})
		if sandboxReady() == nil {
			want("exit code: 3", false, "run_command", map[string]any{"machine": "box", "command": "exit 3"})
			want("left out", false, "run_command", map[string]any{"machine": "box", "command": "yes | head -c 500000"})
		}
	})

	r.ok(r.agent, "remove", "box")
	keys, _ = os.ReadFile(r.authorized)
	if string(keys) != "# my own line\n" {
		t.Fatalf("authorized_keys after remove:\n%s", keys)
	}
	if log := r.ok(r.target, "log"); !strings.Contains(log, "pair") || !strings.Contains(log, "exit 7") && sandboxReady() == nil {
		t.Fatal(log)
	}

	// An expired code
	code = r.share()
	hopHome = r.target
	updateState(func(s *State) error {
		for id := range s.Pairs {
			s.Pairs[id] = time.Now().Add(-time.Minute)
		}
		return nil
	})
	r.fails("expired", r.agent, "add", code)
}
