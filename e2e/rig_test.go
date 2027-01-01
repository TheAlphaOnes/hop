//go:build linux || darwin

package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	// Not used here: it makes go run these tests again when any part changes.
	_ "github.com/TheAlphaOnes/hop/internal/cli"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// rig is two computers in one: a private SSH server, an owner and an agent. The
// settings of this computer stay as they are.
type rig struct {
	t                        *testing.T
	bin, agent, target, ws   string
	secret, authorized, port string
	dir                      string
	server                   *exec.Cmd
	direct                   bool // without SSH
}

// allDirect lets all tests run over the direct connection too. It is a function,
// because go only sees what a test reads after its start, and would otherwise
// give the saved result of the other way.
func allDirect() bool { return os.Getenv("HOP_TEST_VIA") == keys.Direct }

var buildOnce = sync.OnceValues(func() (string, error) {
	if bin := os.Getenv("HOP_BIN"); bin != "" {
		return bin, nil
	}
	dir, err := os.MkdirTemp("", "hop-bin-")
	if err != nil {
		return "", err
	}
	bin := filepath.Join(dir, "hop")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s", out)
	}
	return bin, nil
})

func TestMain(m *testing.M) {
	code := m.Run()
	if bin, err := buildOnce(); err == nil && os.Getenv("HOP_BIN") == "" {
		os.RemoveAll(filepath.Dir(bin))
	}
	os.Exit(code)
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

func (r *rig) share(more ...string) string {
	r.t.Helper()
	if r.direct {
		return regexp.MustCompile(`hop_[\w-]+`).FindString(r.ok(r.target, append([]string{"share", "--direct", "--address", "127.0.0.1", "--name", "box", "--dir", r.ws}, more...)...))
	}
	out := r.ok(r.target, append([]string{"share", "--address", "127.0.0.1", "--port", r.port, "--name", "box", "--dir", r.ws, "--authorized-keys", r.authorized}, more...)...)
	return regexp.MustCompile(`hop_[\w-]+`).FindString(out)
}

// change edits the state of the machine as its owner.
func (r *rig) change(fn func(*machine.State)) {
	r.t.Helper()
	path := filepath.Join(r.target, "machine.json")
	s := &machine.State{}
	if err := store.LoadJSON(path, s); err != nil {
		r.t.Fatal(err)
	}
	fn(s)
	if err := store.SaveJSON(path, s); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) serve() {
	r.t.Helper()
	log, err := os.OpenFile(filepath.Join(r.dir, "sshd.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	defer log.Close()
	r.server = exec.Command("/usr/sbin/sshd", "-D", "-e", "-f", filepath.Join(r.dir, "sshd_config"))
	if r.direct {
		r.server = exec.Command(r.bin, "--home", r.target, "serve")
	}
	r.server.Stderr = log
	if err := r.server.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.reachable()
}

func (r *rig) reachable() {
	r.t.Helper()
	for range 100 {
		if c, err := net.Dial("tcp", "127.0.0.1:"+r.port); err == nil {
			c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.t.Fatal("the server did not start")
}

var lastPort atomic.Int32

// freePort gives one that no other test gets, and not one of those that the system
// gives to outgoing connections: such a port could be taken again before its use.
func freePort(t *testing.T) string {
	t.Helper()
	for range 1000 {
		port := 10000 + (os.Getpid()*61+int(lastPort.Add(1)))%22000
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			l.Close()
			return strconv.Itoa(port)
		}
	}
	t.Fatal("no free port")
	return ""
}

func newRig(t *testing.T) *rig { return newRigVia(t, allDirect()) }

func newRigVia(t *testing.T, direct bool) *rig {
	t.Helper()
	t.Parallel()
	return oneMoreRig(t, direct)
}

// oneMoreRig is for a test that has one already.
func oneMoreRig(t *testing.T, direct bool) *rig {
	t.Helper()
	if _, err := os.Stat("/usr/sbin/sshd"); err != nil && !direct {
		t.Skip("no sshd")
	}
	bin, err := buildOnce()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := func(s string) string { return filepath.Join(dir, s) }
	r := &rig{t: t, dir: dir, bin: p("bin/hop"), agent: p("agent home"), target: p("target home"), ws: p("work space"), secret: p("secret.txt"), authorized: p("authorized_keys"), direct: direct}
	if err := os.Mkdir(p("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	// While it is open for writing, a process that another test starts would get
	// it too, and nobody could run it: "text file busy".
	syscall.ForkLock.RLock()
	err = os.WriteFile(r.bin, data, 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(r.secret, []byte("TOPSECRET"), 0o600)
	os.WriteFile(r.authorized, []byte("# my own line\n"), 0o600)
	if !direct {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", p("hostkey")).CombinedOutput(); err != nil {
			t.Fatalf("%s", out)
		}
	}
	r.port = freePort(t)
	conf := fmt.Sprintf("ListenAddress 127.0.0.1\nPort %s\nHostKey %s\nAuthorizedKeysFile %q\nPidFile none\nStrictModes no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nMaxStartups 100\n", r.port, p("hostkey"), r.authorized)
	os.WriteFile(p("sshd_config"), []byte(conf), 0o600)
	if direct {
		r.ok(r.target, "config", "listen", "127.0.0.1:"+r.port)
	}
	r.serve()
	t.Cleanup(func() {
		r.hop(r.target, "kill")
		r.server.Process.Kill()
		r.server.Wait()
		// It would stay for a minute, and keep the space of this program so long.
		exec.Command("pkill", "-f", regexp.QuoteMeta("--home "+r.agent+" hold ")).Run()
		if t.Failed() {
			b, _ := os.ReadFile(p("sshd.log"))
			for line := range strings.Lines(string(b)) {
				if !strings.Contains(line, "BSM audit") {
					t.Logf("sshd: %s", line)
				}
			}
			b, _ = os.ReadFile(filepath.Join(r.target, "log.jsonl"))
			t.Logf("log:\n%s", b)
		}
	})
	return r
}

// paired is a rig after the pairing, with the sandbox on.
func paired(t *testing.T) *rig { return pairedVia(t, allDirect()) }

func pairedVia(t *testing.T, direct bool) *rig {
	t.Helper()
	if err := sandbox.Ready(); err != nil {
		if os.Getenv("HOP_TEST_SANDBOX") != "" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	if want := os.Getenv("HOP_TEST_SANDBOX"); want == sandbox.Builtin && sandbox.Kind() != want {
		t.Fatalf("the sandbox is %s", sandbox.Kind())
	}
	r := newRigVia(t, direct)
	r.ok(r.agent, "add", r.share())
	return r
}

func newKey() (ed25519.PrivateKey, string, error) {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	line, err := keys.PublicLine(k)
	return k, line, err
}
