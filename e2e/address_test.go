//go:build linux || darwin

package e2e

import (
	"bufio"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// listen gives an address of this computer at which serve answers each
// connection, until the test ends or stop is called.
func listen(t *testing.T, serve func(net.Conn)) (address string, stop func()) {
	t.Helper()
	onlyTCP(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var open []net.Conn
	stopped := false
	stop = func() {
		mu.Lock()
		defer mu.Unlock()
		stopped = true
		l.Close()
		for _, c := range open {
			c.Close()
		}
	}
	t.Cleanup(stop)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if stopped {
				c.Close()
			}
			open = append(open, c)
			mu.Unlock()
			go serve(c)
		}
	}()
	return l.Addr().String(), stop
}

// way is one more address of the machine of a rig: it passes all on.
type way struct {
	address string
	stop    func()
	live    atomic.Int32
	down    atomic.Bool  // it closes what comes, for a while
	refused atomic.Int32 // how often it did
}

func (r *rig) way() *way {
	w := &way{}
	w.address, w.stop = listen(r.t, func(c net.Conn) {
		defer c.Close()
		if w.down.Load() {
			w.refused.Add(1)
			return
		}
		to, err := net.Dial("tcp", "127.0.0.1:"+r.port)
		if err != nil {
			return
		}
		defer to.Close()
		w.live.Add(1)
		defer w.live.Add(-1)
		go func() {
			io.Copy(to, c)
			to.Close()
		}()
		io.Copy(c, to)
	})
	return w
}

// dead is an address at which nothing listens.
func dead(t *testing.T) string {
	address, stop := listen(t, func(net.Conn) {})
	stop()
	return address
}

// route gives the machine of the agent exactly these addresses, in this order.
func (r *rig) route(addresses ...string) {
	r.t.Helper()
	r.ok(r.agent, "address", "box", "--add", addresses[0], "--first")
	for _, a := range r.addresses() {
		if a != addresses[0] {
			r.ok(r.agent, "address", "box", "--remove", a)
		}
	}
	for _, a := range addresses[1:] {
		r.ok(r.agent, "address", "box", "--add", a)
	}
	if got := r.addresses(); !slices.Equal(got, addresses) {
		r.t.Fatal(got, addresses)
	}
}

func (r *rig) addresses() []string {
	r.t.Helper()
	var list []struct {
		Address string
		Port    int
		Also    []string
	}
	if err := json.Unmarshal([]byte(r.ok(r.agent, "list", "--json")), &list); err != nil || len(list) != 1 {
		r.t.Fatal(list, err)
	}
	return append([]string{net.JoinHostPort(list[0].Address, fmt.Sprint(list[0].Port))}, list[0].Also...)
}

// shortHome lets ssh share connections, which needs a short path.
func (r *rig) shortHome() {
	r.t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hop")
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { os.RemoveAll(dir) })
	r.agent = dir
}

func addressRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.shortHome()
	r.ok(r.agent, "add", r.share("--mode", "full"))
	return r
}

func TestAddressList(t *testing.T) {
	r := addressRig(t)
	real := "127.0.0.1:" + r.port
	r.ok(r.agent, "address", "box", "--add", "box.example.com")
	r.ok(r.agent, "address", "box", "--add", "[::1]:4670")
	r.ok(r.agent, "address", "box", "--add", "::1", "--first")
	v6 := net.JoinHostPort("::1", r.port)
	if got, want := r.addresses(), []string{v6, real, "box.example.com:" + r.port, "[::1]:4670"}; !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if out := r.ok(r.agent, "list"); !strings.Contains(out, "@::1:"+r.port+" +3") {
		t.Fatal(out)
	}
	r.fails("already", r.agent, "address", "box", "--add", "box.example.com")
	r.fails("say which one", r.agent, "address", "box", "--remove", "::1")
	r.fails("has no address", r.agent, "address", "box", "--remove", "other")
	r.fails("bad address", r.agent, "address", "box", "--add", "a b")
	r.fails("--first is for --add", r.agent, "address", "box", "--first")
	r.fails("either alone", r.agent, "address", "box", "host", "--add", "other")
	r.ok(r.agent, "address", "box", "--remove", "[::1]:4670")
	r.ok(r.agent, "address", "box", "--remove", "box.example.com")
	r.ok(r.agent, "address", "box", "--remove", "::1")
	r.fails("only address", r.agent, "address", "box", "--remove", "127.0.0.1")

	gone := dead(t)
	r.ok(r.agent, "address", "box", "--add", gone, "--first")
	var states []struct {
		Address       string
		Answers, Used bool
		Error         string
	}
	if err := json.Unmarshal([]byte(r.ok(r.agent, "address", "box", "--json")), &states); err != nil || len(states) != 2 ||
		states[0].Answers || states[0].Used || states[0].Error == "" || !states[1].Answers || !states[1].Used || states[1].Address != real {
		t.Fatal(states, err)
	}
	if out := r.ok(r.agent, "address", "box"); !strings.Contains(out, "nothing listens there") || !strings.Contains(out, "used") {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "status", "box"); !strings.Contains(out, "online") {
		t.Fatal(out)
	}

	// One address alone replaces all, as before.
	r.ok(r.agent, "address", "box", real)
	if got := r.addresses(); !slices.Equal(got, []string{real}) {
		t.Fatal(got)
	}
}

func TestFirstAddressDead(t *testing.T) {
	r := addressRig(t)
	gone := dead(t)
	real := "127.0.0.1:" + r.port
	r.route(gone, real)
	if out := r.ok(r.agent, "run", "box", "echo hi"); out != "hi\n" {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "status", "box"); !strings.Contains(out, "at "+real) {
		t.Fatal(out)
	}
	// Each way in to a machine goes through the same choice.
	r.ok(r.agent, "info", "box")
	file := filepath.Join(r.dir, "local.txt")
	os.WriteFile(file, []byte("along"), 0o600)
	forget := func() { os.Remove(filepath.Join(r.agent, "routes", "box")) }
	forget()
	r.ok(r.agent, "copy", file, "box:sent.txt")
	forget()
	api := exec.Command(r.bin, "--home", r.agent, "api")
	in, err := api.StdinPipe() // closing it would mean that the program leaves
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	go io.WriteString(in, `{"v":1,"op":"read","machine":"box","path":"sent.txt"}`+"\n")
	if out, err := api.Output(); err != nil || !strings.Contains(string(out), `"data":"YWxvbmc="`) {
		t.Fatal(string(out), err)
	}
	r.ok(r.agent, "rename", "box", "attic")
	if _, err := os.Stat(filepath.Join(r.agent, "routes", "attic")); err != nil {
		t.Fatal(err)
	}
	r.ok(r.agent, "run", "attic", "true")
	r.ok(r.agent, "remove", "attic")
	if left, _ := os.ReadDir(filepath.Join(r.agent, "routes")); len(left) > 0 {
		t.Fatal(left)
	}
}

// impostor is another computer at an address of the machine, with a key of its
// own, which takes all that it gets. asked counts what reached it.
func (r *rig) impostor() (address string, asked *atomic.Int32) {
	r.t.Helper()
	asked = &atomic.Int32{}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		r.t.Fatal(err)
	}
	var serve func(net.Conn)
	if r.direct {
		door, err := direct.NewDoor(key, func(string) error { return nil })
		if err != nil {
			r.t.Fatal(err)
		}
		serve = func(c net.Conn) {
			defer c.Close()
			in, _, err := door.Greet(r.t.Context(), c)
			if err != nil {
				return
			}
			w := direct.NewConn(in)
			defer w.Close()
			w.Welcome()
			if line, _ := bufio.NewReader(w).ReadString('\n'); line != "" {
				asked.Add(1)
			}
		}
	} else {
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			r.t.Fatal(err)
		}
		// Who tries to log in here would send its request next.
		conf := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			asked.Add(1)
			return nil, nil
		}}
		conf.AddHostKey(signer)
		serve = func(c net.Conn) {
			defer c.Close()
			if conn, _, _, err := ssh.NewServerConn(c, conf); err == nil {
				conn.Close()
			}
		}
	}
	address, _ = listen(r.t, serve)
	return address, asked
}

func TestAnotherComputerAtAnAddress(t *testing.T) {
	r := addressRig(t)
	other, asked := r.impostor()
	r.route(other, "127.0.0.1:"+r.port)
	if out := r.ok(r.agent, "run", "box", "echo hi"); out != "hi\n" {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "address", "box"); !strings.Contains(out, "another key") {
		t.Fatal(out)
	}
	// Alone with one that is dead, it is told as what it is.
	r.route(other, dead(t))
	r.fails("another key", r.agent, "run", "box", "true")
	r.route(dead(t), dead(t))
	r.fails("none of its addresses answers", r.agent, "run", "box", "true")
	if n := asked.Load(); n != 0 {
		t.Fatalf("the other computer was asked %d times", n)
	}
}

func TestSilentAddress(t *testing.T) {
	r := addressRig(t)
	silent, _ := listen(t, func(net.Conn) {})
	r.route(silent, "127.0.0.1:"+r.port)
	began := time.Now()
	r.ok(r.agent, "run", "box", "true")
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("it took %s", took)
	}
}

func TestRememberedAddressDies(t *testing.T) {
	r := addressRig(t)
	a, b := r.way(), r.way()
	r.route(a.address, b.address)
	for _, args := range [][]string{{"run", "box", "echo hi"}, {"info", "box"}} {
		r.ok(r.agent, "run", "box", "true")
		used, err := os.ReadFile(filepath.Join(r.agent, "routes", "box"))
		if err != nil {
			t.Fatal(err)
		}
		if string(used) == a.address {
			a.stop()
		} else {
			b.stop()
		}
		r.ok(r.agent, args...)
		a, b = r.way(), r.way()
		r.route(a.address, b.address)
	}
}

// The one that is in use dies in the middle of a session, which goes on through
// the other one.
func TestSessionChangesItsAddress(t *testing.T) {
	r := addressRig(t)
	a, b := r.way(), r.way()
	r.route(a.address, b.address)
	r.goesOn(a, b, func(used *way) { used.stop() })
}

// Between two networks, there may be only another computer at one of the
// addresses. The session waits for the machine, and tells that one nothing.
func TestSessionPassesAnotherComputer(t *testing.T) {
	r := addressRig(t)
	other, asked := r.impostor()
	a, b := r.way(), r.way()
	b.down.Store(true)
	r.route(a.address, other, b.address)
	r.goesOn(a, b, func(used *way) {
		used.stop()
		eventually(t, func() bool { return b.refused.Load() > 2 })
		b.down.Store(false)
	})
	if n := asked.Load(); n != 0 {
		t.Fatalf("the other computer was asked %d times", n)
	}
}

// goesOn sends lines through cat on the machine, and moves in the middle. All
// must come back, each once.
func (r *rig) goesOn(a, b *way, move func(used *way)) {
	t := r.t
	t.Helper()
	cmd := exec.Command(r.bin, "--home", r.agent, "exec", "box", "--", "cat")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out, notes safeBuffer
	cmd.Stdout, cmd.Stderr = &out, &notes
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	sent := ""
	send := func(from, to int) {
		for i := from; i < to; i++ {
			line := fmt.Sprintf("line %d\n", i)
			sent += line
			if _, err := io.WriteString(in, line); err != nil {
				t.Fatal(err)
			}
		}
	}
	send(0, 500)
	eventually(t, func() bool { return strings.Contains(out.String(), "line 499\n") })
	used, other := a, b
	if b.live.Load() > 0 {
		used, other = b, a
	}
	if used.live.Load() == 0 || other.live.Load() != 0 {
		t.Fatal("it should use one of them", a.live.Load(), b.live.Load())
	}
	move(used)
	send(500, 1000)
	in.Close()
	done := make(chan error)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err, notes.String())
		}
	case <-time.After(40 * time.Second):
		t.Fatal("the session did not end", notes.String())
	}
	if out.String() != sent {
		t.Fatalf("got %d bytes of %d: %s", len(out.String()), len(sent), notes.String())
	}
	if log := r.ok(r.target, "log"); !strings.Contains(log, `"attach"`) {
		t.Fatal("the connection was to be made again", log)
	}
}

// An SSH server blocks who connects often without logging in, so of many
// requests at once only one may look for the machine.
func TestBurstLooksOnce(t *testing.T) {
	r := newRigVia(t, false)
	r.shortHome()
	r.ok(r.agent, "add", r.share("--mode", "full"))
	r.route(dead(t), "127.0.0.1:"+r.port)
	probes := func() int {
		b, _ := os.ReadFile(filepath.Join(r.dir, "sshd.log"))
		return strings.Count(string(b), "[preauth]")
	}
	before := probes()
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			if out, err := exec.Command(r.bin, "--home", r.agent, "run", "box", "true").CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
	all.Wait()
	if n := probes() - before; n > 2 {
		t.Fatalf("the server was asked %d times", n)
	}
}

func TestShareAddresses(t *testing.T) {
	r := newRig(t)
	r.shortHome()
	code, err := keys.ParseCode(r.share("--address", "nothing.invalid,127.0.0.1", "--mode", "full"))
	if err != nil {
		t.Fatal(err)
	}
	if want := net.JoinHostPort("127.0.0.1", r.port); code.Address != "nothing.invalid" || !slices.Equal(code.Also, []string{want}) {
		t.Fatal(code.Address, code.Also)
	}
	// Pairing takes the address that works.
	r.ok(r.agent, "add", code.String())
	r.ok(r.agent, "run", "box", "true")
	if got := r.addresses(); len(got) != 2 {
		t.Fatal(got)
	}
	// Only what was asked goes in the code, also from the settings.
	r.ok(r.target, "config", "address", "one.example,two.example")
	args := []string{"share", "--json", "--dir", r.ws}
	if r.direct {
		args = append(args, "--direct") // as an older hop asks for it
	} else {
		args = append(args, "--direct=false", "--port", r.port, "--authorized-keys", r.authorized)
	}
	out := r.ok(r.target, args...)
	var shared struct{ Code string }
	if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &shared); err != nil {
		t.Fatal(err, out)
	}
	if code, err = keys.ParseCode(shared.Code); err != nil || code.Address != "one.example" ||
		!slices.Equal(code.Also, []string{net.JoinHostPort("two.example", fmt.Sprint(code.Port))}) {
		t.Fatal(code.Address, code.Also, err)
	}
}

// safeBuffer is read while a program still writes to it.
type safeBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A watch also has to pass a network where another computer has an address of the
// machine, and must not end there.
func TestWatchPassesAnotherComputer(t *testing.T) {
	r := addressRig(t)
	other, asked := r.impostor()
	a, b := r.way(), r.way()
	b.down.Store(true)
	r.route(a.address, other, b.address)
	w := r.watch(r.agent, watchBox)
	w.event(proto.EventState)
	a.stop()
	w.link("lost")
	eventually(t, func() bool { return b.refused.Load() > 2 })
	b.down.Store(false)
	w.link("back")
	w.event(proto.EventState)
	if n := asked.Load(); n != 0 {
		t.Fatalf("the other computer was asked %d times", n)
	}
}
