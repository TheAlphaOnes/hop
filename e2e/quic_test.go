//go:build linux || darwin

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/keys"
)

func mayUseQUIC() bool {
	v := os.Getenv("HOP_TRANSPORT")
	return v == "quic" || v == "auto"
}

// onlyTCP is for what stands in between and understands nothing else. The same
// over UDP is in this file.
func onlyTCP(t *testing.T) {
	t.Helper()
	if os.Getenv("HOP_TRANSPORT") == "quic" {
		t.Skip("it passes on only TCP")
	}
}

// udpCutter stands between the client and hop serve. What it cuts hears nothing
// any more, as when a network is gone.
type udpCutter struct {
	front *net.UDPConn
	mu    sync.Mutex
	ways  map[string]*net.UDPConn // nil is one that was cut
	bytes int                     // since the last cut
}

func newUDPCutter(t *testing.T, to string) *udpCutter {
	t.Helper()
	front, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	c := &udpCutter{front: front, ways: map[string]*net.UDPConn{}}
	t.Cleanup(func() { front.Close(); c.cut() })
	server, err := net.ResolveUDPAddr("udp", "127.0.0.1:"+to)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		b := make([]byte, 64<<10)
		for {
			n, from, err := front.ReadFromUDP(b)
			if err != nil {
				return
			}
			c.mu.Lock()
			back, known := c.ways[from.String()]
			if !known {
				if back, err = net.DialUDP("udp", nil, server); err != nil {
					c.mu.Unlock()
					continue
				}
				c.ways[from.String()] = back
				go c.answers(back, from)
			}
			c.bytes += n
			c.mu.Unlock()
			if back != nil {
				back.Write(b[:n])
			}
		}
	}()
	return c
}

func (c *udpCutter) answers(back *net.UDPConn, client *net.UDPAddr) {
	b := make([]byte, 64<<10)
	for {
		n, err := back.Read(b)
		if err != nil {
			return
		}
		c.front.WriteToUDP(b[:n], client)
	}
}

func (c *udpCutter) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for from, back := range c.ways {
		if back != nil {
			back.Close()
			c.ways[from] = nil
		}
	}
	c.bytes = 0
}

// passed is how much came from clients since the last cut.
func (c *udpCutter) passed() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// with runs hop as the agent's computer, over this transport.
func (r *rig) with(transport string, args ...string) *exec.Cmd {
	cmd := exec.Command(r.bin, append([]string{"--home", r.agent}, args...)...)
	cmd.Env = append(os.Environ(), "HOP_TRANSPORT="+transport)
	return cmd
}

// port changes where the client looks for the machine.
func (r *rig) lookAt(port int) {
	r.t.Helper()
	path := filepath.Join(r.agent, "machines.json")
	b, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	changed := bytes.ReplaceAll(b, []byte(`"port": `+r.port), fmt.Appendf(nil, `"port": %d`, port))
	if bytes.Equal(b, changed) {
		r.t.Fatalf("no port %s in %s", r.port, b)
	}
	if err := os.WriteFile(path, changed, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// Nothing listens on TCP where the client looks, so all of this went over QUIC.
// Every byte must arrive once and in order, also when the network goes away.
func TestQUICNoByteIsLost(t *testing.T) {
	r := pairedVia(t, true)
	c := newUDPCutter(t, r.port)
	r.lookAt(c.front.LocalAddr().(*net.UDPAddr).Port)

	// auto must find the way too, although TCP is refused at once. Nothing may be
	// written beside the answer: quic-go's advice about the UDP buffers used to
	// land here, and anything that reads the command's output saw it.
	cmd := r.with("auto", "run", "box", "echo hi")
	var autoOut, autoErr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &autoOut, &autoErr
	if err := cmd.Run(); err != nil || autoOut.String() != "hi\n" || autoErr.Len() != 0 {
		t.Fatalf("auto: %v stdout %q stderr %q", err, autoOut.String(), autoErr.String())
	}

	data := make([]byte, 12<<20)
	rand.New(rand.NewSource(1)).Read(data)
	cmd = r.with("quic", "exec", "box", "--", "/bin/sh", "-c", "cat; echo done >&2")
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(data), &out, &errOut
	c.cut() // counts from here
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for range 600 {
		if c.passed() > 2<<20 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if c.passed() <= 2<<20 {
		t.Fatal("it did not begin")
	}
	c.cut()
	if err := cmd.Wait(); err != nil || !bytes.Equal(out.Bytes(), data) || !strings.Contains(errOut.String(), "done") {
		t.Fatalf("%v: %d of %d bytes, %q", err, out.Len(), len(data), errOut.String())
	}
	if c.passed() == 0 {
		t.Fatal("the cut came after the end")
	}
}

// A computer that is not let in any more hears so over QUIC too, and a machine
// where hop does not run says what to do.
func TestQUICRefusals(t *testing.T) {
	r := pairedVia(t, true)
	fails := func(want string) {
		t.Helper()
		if out, err := r.with("quic", "run", "box", "true").CombinedOutput(); err == nil || !strings.Contains(string(out), want) {
			t.Fatalf("want %q, got %v %s", want, err, out)
		}
	}
	if out, err := r.with("quic", "run", "box", "true").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r.ok(r.target, "revoke", strings.Fields(r.ok(r.target, "peers"))[0])
	fails("doesn't accept this computer")
	r.ok(r.target, "serve", "--stop")
	r.server.Wait()
	fails("run `hop serve` on it")
}

// Who is let in and then leaves without a word, as the slower try of a client
// does, must cost no process.
func TestNoGateBeforeARequest(t *testing.T) {
	r := pairedVia(t, true)
	key, err := keys.ReadPrivateKey(filepath.Join(r.agent, "keys", "box"))
	if err != nil {
		t.Fatal(err)
	}
	line, err := os.ReadFile(filepath.Join(r.agent, "keys", "box.host"))
	if err != nil {
		t.Fatal(err)
	}
	gates := func() int {
		out, _ := exec.Command("ps", "-axww", "-o", "command=").Output()
		n := 0
		for l := range strings.Lines(string(out)) {
			if strings.Contains(l, r.target+" gate ") {
				n++
			}
		}
		return n
	}
	w, proven, err := direct.ConnectQUIC(context.Background(), "127.0.0.1:"+r.port, strings.Fields(string(line))[2], key)
	if err != nil || !proven {
		t.Fatal(proven, err)
	}
	defer w.Close()
	time.Sleep(500 * time.Millisecond)
	if n := gates(); n != 0 {
		t.Fatal(n, "gates run for nobody")
	}
	if _, err := w.Write([]byte("{")); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if gates() == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("no gate for a request")
}

// Every hop on the agent's computer uses the same connection, and the rights still
// count for each request.
func TestQUICSharedConnection(t *testing.T) {
	r := newRigVia(t, true)
	short, err := os.MkdirTemp("/tmp", "hop") // the path of a socket has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	r.agent = short
	r.ok(r.agent, "add", r.share("--mode", "full"))
	c := newUDPCutter(t, r.port)
	r.lookAt(c.front.LocalAddr().(*net.UDPAddr).Port)
	connections := func() int { // each has a port of its own
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.ways)
	}

	var all sync.WaitGroup
	for i := range 20 {
		all.Go(func() {
			want := fmt.Sprintf("%d\n", i)
			if out, err := r.with("quic", "run", "box", fmt.Sprintf("sleep 1; echo %d", i)).CombinedOutput(); err != nil || string(out) != want {
				t.Errorf("%v: %q, not %q", err, out, want)
			}
		})
	}
	all.Wait()
	if n := connections(); n != 1 {
		t.Fatal(n, "connections")
	}

	// Who is killed says nothing, but hop hold sees it, so nobody waits for silence.
	cmd := r.with("quic", "run", "--keep", "0", "box", ticker)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.waitFile("tick")
	cmd.Process.Kill()
	cmd.Wait()
	r.stillWithin(3 * time.Second)

	// A connection that died, as after a sleep or in another network, costs a moment.
	c.cut()
	start := time.Now()
	if out, err := r.with("quic", "run", "box", "echo hi").CombinedOutput(); err != nil || string(out) != "hi\n" {
		t.Fatalf("%v %s", err, out)
	}
	t.Logf("%v after the cut", time.Since(start).Round(time.Millisecond))
	if n := connections(); n != 2 {
		t.Fatal(n, "connections after the cut")
	}

	// Without access, the connection that is open is worth nothing.
	r.ok(r.target, "revoke", strings.Fields(r.ok(r.target, "peers"))[0])
	if out, err := r.with("quic", "run", "box", "true").CombinedOutput(); err == nil || !strings.Contains(string(out), "doesn't accept this computer") {
		t.Fatalf("%v %s", err, out)
	}
}
