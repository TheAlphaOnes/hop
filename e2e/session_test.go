//go:build linux || darwin

package e2e

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// cutter stands between the client and sshd, and can cut all connections.
type cutter struct {
	l     net.Listener
	to    string
	mu    sync.Mutex
	conns []net.Conn
	cuts  int
	down  bool
}

func newCutter(t *testing.T, to string) *cutter {
	t.Helper()
	onlyTCP(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &cutter{l: l, to: to}
	t.Cleanup(func() { l.Close(); c.cut() })
	go func() {
		for {
			a, err := l.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", "127.0.0.1:"+to)
			c.mu.Lock()
			if err != nil || c.down {
				a.Close()
				c.mu.Unlock()
				continue
			}
			c.conns = append(c.conns, a, b)
			c.mu.Unlock()
			go func() { io.Copy(a, b); a.Close() }()
			go func() { io.Copy(b, a); b.Close() }()
		}
	}()
	return c
}

func (c *cutter) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, x := range c.conns {
		x.Close()
	}
	if len(c.conns) > 0 {
		c.cuts++
	}
	c.conns = nil
}

// setDown cuts all, and lets nothing through while down.
func (c *cutter) setDown(down bool) {
	c.mu.Lock()
	c.down = down
	c.mu.Unlock()
	if down {
		c.cut()
	}
}

// through sends the client over the cutter.
func (r *rig) through(c *cutter) {
	r.t.Helper()
	path := filepath.Join(r.agent, "machines.json")
	b, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	port := c.l.Addr().(*net.TCPAddr).Port
	os.WriteFile(path, bytes.ReplaceAll(b, []byte(`"port": `+r.port), []byte(fmt.Sprint(`"port": `, port))), 0o600)
}

// Every byte must arrive once and in order, however often the connection dies.
func TestNoByteIsLost(t *testing.T) {
	r := paired(t)
	c := newCutter(t, r.port)
	r.through(c)
	data := make([]byte, 12<<20)
	rand.New(rand.NewSource(1)).Read(data)
	cmd := exec.Command(r.bin, "--home", r.agent, "exec", "box", "--", "/bin/sh", "-c", "cat; echo done >&2")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	in, _ := cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	go func() {
		for c.cuts < 8 {
			select {
			case <-stop:
				return
			case <-time.After(time.Duration(400+rand.Intn(600)) * time.Millisecond):
				c.cut()
			}
		}
	}()
	go func() { // slowly, so that many cuts hit it
		for p := data; len(p) > 0; {
			n := min(len(p), 100_000)
			in.Write(p[:n])
			p = p[n:]
			time.Sleep(30 * time.Millisecond)
		}
		in.Close()
	}()
	timer := time.AfterFunc(50*time.Second, func() { cmd.Process.Kill() })
	err := cmd.Wait()
	timer.Stop()
	close(stop)
	if err != nil || sha256.Sum256(out.Bytes()) != sha256.Sum256(data) || errOut.String() != "done\n" {
		t.Fatalf("%v after %d cuts: got %d of %d bytes, %q", err, c.cuts, out.Len(), len(data), errOut.String())
	}
	if c.cuts < 3 {
		t.Fatalf("only %d cuts, so this proves nothing", c.cuts)
	}
	t.Logf("%d cuts", c.cuts)
}

func TestExecIsLikeALocalProcess(t *testing.T) {
	r := paired(t)
	run := func(stdin string, args ...string) (string, string, int) {
		cmd := exec.Command(r.bin, append([]string{"--home", r.agent, "exec"}, args...)...)
		var out, errOut bytes.Buffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errOut
		cmd.Run()
		return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
	}
	if o, e, code := run("a\nb\n", "box", "--", "/bin/sh", "-c", "read x; echo got $x; cat; echo bad >&2; exit 4"); o != "got a\nb\n" || e != "bad\n" || code != 4 {
		t.Errorf("%q %q %d", o, e, code)
	}
	// Arguments arrive as they are. No shell sees them.
	if o, _, _ := run("", "box", "--", "printf", "[%s]", "a b", "$HOME", "'\"", "", "é\n"); o != "[a b][$HOME]['\"][][é\n]" {
		t.Errorf("%q", o)
	}
	if o, _, code := run("", "box", "--", "no-such-program"); o != "" || code == 0 {
		t.Errorf("%q %d", o, code)
	}
	// A program that never reads must not hold up its own end.
	if _, _, code := run(strings.Repeat("x", 5<<20), "box", "--", "/bin/sh", "-c", "exit 6"); code != 6 {
		t.Errorf("code %d", code)
	}
}

// As in a terminal, where ctrl+c goes to the whole group, also to ssh.
func TestSignalsReachTheCommand(t *testing.T) {
	r := paired(t)
	var out bytes.Buffer
	cmd := exec.Command(r.bin, "--home", r.agent, "exec", "box", "--", "/bin/sh", "-c", "trap 'echo saved; exit 9' TERM INT; echo ready > ready2; while true; do sleep 0.1; done")
	cmd.Stdout = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Start()
	r.waitFile("ready2")
	syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
	cmd.Wait()
	if out.String() != "saved\n" || cmd.ProcessState.ExitCode() != 9 {
		t.Fatalf("%q %v", out.String(), cmd.ProcessState)
	}
}

func TestJobGoesOnAlone(t *testing.T) {
	r := paired(t)
	job := strings.TrimSpace(r.ok(r.agent, "start", "box", "echo one; sleep 2; echo two; exit 5"))
	r.server.Process.Kill() // no connection at all for a while
	r.server.Wait()
	time.Sleep(2500 * time.Millisecond)
	r.serve()
	if out := r.ok(r.agent, "logs", "box", job); !strings.HasPrefix(out, "one\ntwo\n") || !strings.Contains(out, "exit code: 5") {
		t.Fatal(out)
	}
	out, _ := r.hop(r.agent, "logs", "-f", "box", job)
	if !strings.HasPrefix(out, "one\ntwo\n") {
		t.Fatal(out)
	}
	r.fails("no session", r.agent, "logs", "box", "../../../../etc")
	r.fails("no session", r.agent, "logs", "box", "0123456789abcdef")
}

// When the keeper is killed, the job is lost, and nothing pretends otherwise.
func TestLostKeeper(t *testing.T) {
	r := paired(t)
	job := strings.TrimSpace(r.ok(r.agent, "start", "box", ticker))
	r.waitFile("tick")
	if out, err := exec.Command("pkill", "-KILL", "-f", "keeper "+job).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if out := r.ok(r.agent, "jobs", "box"); !strings.Contains(out, "lost") {
		t.Fatal(out)
	}
	r.ok(r.agent, "run", "box", "true") // a Mac cleans up when the next one starts
	r.ticks(false)
}

func TestGit(t *testing.T) {
	r := paired(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	bin := filepath.Dir(r.bin)
	repo := filepath.Join(r.dir, "my repo")
	os.Mkdir(repo, 0o700)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "HOP_HOME="+r.agent, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	os.Symlink(r.bin, filepath.Join(bin, "git-remote-hop"))
	git("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one"), 0o600)
	git("add", ".")
	git("commit", "-qm", "one")
	git("push", "-q", "hop://box/code/my app", "main")
	if b, _ := os.ReadFile(filepath.Join(r.ws, "code/my app/a.txt")); string(b) != "one" {
		t.Fatalf("the files are not there: %q", b)
	}
	// An agent works there on a branch of its own, and the work comes back.
	r.ok(r.agent, "run", "--dir", "code/my app", "box", "git checkout -q -b agent && echo two > a.txt && git -c user.name=b -c user.email=b@example.com commit -qam two")
	git("fetch", "-q", "hop://box/code/my app", "agent:agent")
	if out := git("show", "agent:a.txt"); out != "two\n" {
		t.Fatal(out)
	}
	os.WriteFile(filepath.Join(repo, "b.txt"), []byte("three"), 0o600)
	git("add", ".")
	git("commit", "-qm", "three")
	git("push", "-q", "hop://box/code/my app", "main")
	git("clone", "-q", "hop://box/code/my app", "copy")
}

// A program can write and leave at once.
func TestInputBeforeLeaving(t *testing.T) {
	r := paired(t)
	for i := range 5 {
		name := fmt.Sprintf("got%d", i)
		cmd := exec.Command(r.bin, "--home", r.agent, "api")
		cmd.Stdin = strings.NewReader(`{"v":1,"op":"start","machine":"box","input":true,"keep":60,"command":["/bin/sh","-c","read x; echo $x > ` + name + `"]}
{"in":"aGVsbG8K"}
`)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		r.waitFile(name)
	}
}
