//go:build !windows

package client

// hop hold keeps one connection over QUIC to a machine, and lends it to each hop on
// this computer that has a request, as ssh does with ControlMaster. So only the
// first request greets the machine. It decides nothing: the machine starts a gate
// for each request and looks at the rights again.

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

const (
	// holdFor is how long a connection that nobody uses stays.
	holdFor = time.Minute
	// holdAnswer is how long a connection that is there has to take a request. One
	// from before a sleep, or from another network, is dead and does not say so.
	holdAnswer = 3 * time.Second
	holdDial   = 10 * time.Second
	// longestHold is what fits in the address of a socket, on each system.
	longestHold = 100
)

// holdReply is the first line that hop hold says to each that comes.
type holdReply struct {
	OK     bool   `json:"ok,omitempty"`
	Why    string `json:"why,omitempty"` // a name of holdReasons, or empty
	Proven bool   `json:"proven,omitempty"`
	Text   string `json:"text,omitempty"`
}

var holdReasons = map[string]error{"key": direct.ErrOtherKey, "refused": direct.ErrRefused, "silent": direct.ErrSilent}

func (r holdReply) err() error {
	if why, ok := holdReasons[r.Why]; ok {
		return fmt.Errorf("%w (%s)", why, r.Text)
	}
	return errors.New(r.Text)
}

func replyFor(proven bool, err error) holdReply {
	r := holdReply{OK: err == nil, Proven: proven}
	if err != nil {
		r.Text = err.Error()
	}
	for name, why := range holdReasons {
		if errors.Is(err, why) {
			r.Why = name
		}
	}
	return r
}

// holdPath is the socket of the hop hold for this address, or empty when there can
// be none.
func holdPath(t Target, address string) string {
	// A code works for only one connection.
	if t.fresh || strings.HasSuffix(t.key, ".once") {
		return ""
	}
	key, err := os.ReadFile(t.key)
	if err != nil {
		return ""
	}
	host, err := os.ReadFile(t.hostFile)
	if err != nil {
		return ""
	}
	// All that makes it another machine, or another access to it, is in the name.
	// Another version of hop may talk in another way.
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q", key, host, address, proto.Hop))
	path := filepath.Join(store.Home, "quic", fmt.Sprintf("%x", sum[:8]))
	if len(path) > longestHold {
		return ""
	}
	return path
}

// heldWire is a request on the connection of hop hold.
type heldWire struct {
	*direct.Conn
	r *bufio.Reader
}

func (w heldWire) Read(p []byte) (int, error) { return w.r.Read(p) }

// viaHold asks hop hold for a place on its connection, and starts it when it does
// not run. errNoHold means that nothing was tried.
func viaHold(ctx context.Context, t Target, address string) (wired, bool, error) {
	path := holdPath(t, address)
	if path == "" {
		return nil, false, errNoHold
	}
	c, err := net.Dial("unix", path)
	if err != nil {
		if c, err = startHold(t.Name, address, path); err != nil {
			return nil, false, errNoHold
		}
	}
	w := heldWire{Conn: direct.NewConn(c)}
	w.r = bufio.NewReaderSize(w.Conn, 64<<10)
	stop := context.AfterFunc(ctx, func() { w.Close() })
	late := time.AfterFunc(holdAnswer+holdDial+time.Second, func() { w.Close() })
	line, err := proto.ReadLine(w.r)
	late.Stop()
	if !stop() {
		w.Close()
		return nil, false, ctx.Err()
	}
	var reply holdReply
	if err != nil || json.Unmarshal(line, &reply) != nil { // it ended just now
		w.Close()
		return nil, false, errNoHold
	}
	if !reply.OK {
		w.Close()
		return nil, reply.Proven, reply.err()
	}
	return w, true, nil
}

// startHold starts one, unless another process just did. The socket is there
// before it runs, so nobody has to wait for it.
func startHold(name, address, path string) (net.Conn, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	unlock, err := store.Lock(filepath.Join("quic", filepath.Base(path)))
	if err != nil {
		return nil, err
	}
	defer unlock()
	if c, err := net.Dial("unix", path); err == nil {
		return c, nil
	}
	os.Remove(path)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer l.Close()
	l.SetUnlinkOnClose(false)
	f, err := l.File()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "--home", store.Home, "hold", name, address, path)
	cmd.Dir, cmd.ExtraFiles = "/", []*os.File{f}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // ctrl+c is not for it
	if err := cmd.Start(); err != nil {
		os.Remove(path)
		return nil, err
	}
	cmd.Process.Release()
	return net.Dial("unix", path)
}

// dialed is a connection that is there, or on its way, or failed.
type dialed struct {
	done chan struct{}
	link *direct.Link
	err  error
}

type holder struct {
	dial func(context.Context) (*direct.Link, error)
	stop func() // ends the whole process

	mu   sync.Mutex
	last *dialed // the one for new requests
	busy int
	idle *time.Timer
}

// Hold runs until nobody has used the connection for a while. Its socket is the
// file with number 3. When ctx ends, it leaves at once: who uses the connection makes
// one of its own and goes on.
func Hold(ctx context.Context, name, address, path string) error {
	t, err := FindMachine(name)
	if err != nil {
		return err
	}
	hostKey, err := pinnedKey(t)
	if err != nil {
		return err
	}
	key, err := keys.ReadPrivateKey(t.key)
	if err != nil {
		return err
	}
	l, err := net.FileListener(os.NewFile(3, "socket"))
	if err != nil {
		return err
	}
	ended := make(chan struct{})
	go func() { defer close(ended); hold(l, path, address, hostKey, key) }()
	select {
	case <-ended:
	case <-ctx.Done():
		os.Remove(path)
	}
	return nil
}

func hold(l net.Listener, path, address, hostKey string, key ed25519.PrivateKey) {
	h := &holder{dial: func(ctx context.Context) (*direct.Link, error) { return direct.DialQUIC(ctx, address, hostKey, key) }}
	// First the name goes away, so that who comes from now on starts another one.
	// Who is waiting already hears the end, and connects by itself.
	h.stop = sync.OnceFunc(func() { os.Remove(path); l.Close() })
	h.idle = time.AfterFunc(holdFor, h.stopUnused)
	var lent sync.WaitGroup
	for {
		c, err := l.Accept()
		if err != nil {
			break
		}
		h.mu.Lock()
		h.busy++
		h.idle.Stop()
		h.mu.Unlock()
		lent.Go(func() { h.lend(c) })
	}
	lent.Wait() // one can come in the moment in which this ends
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last != nil {
		h.forget(h.last)
	}
}

func (h *holder) stopUnused() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy == 0 {
		h.stop()
	}
}

// lend serves one hop until it or the machine is done.
func (h *holder) lend(c net.Conn) {
	w := direct.NewConn(c)
	s, proven, err := h.open()
	defer func() {
		w.Close()
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.busy--; h.busy > 0 {
			return
		}
		if h.idle.Reset(holdFor); err != nil { // nothing worth keeping
			h.idle.Reset(0)
		}
	}()
	(&proto.Lines{W: w}).Send(replyFor(proven, err))
	if err != nil {
		w.CloseWrite()
		return
	}
	left := make(chan struct{})
	go func() {
		defer close(left)
		defer s.Close() // the machine hears at once that this hop is gone, also when it was killed
		if _, err := io.Copy(s, w); err == nil {
			s.CloseWrite()
			w.Gone()
		}
	}()
	if _, err := io.Copy(w, s); err != nil { // lost, which must not look like the end
		w.Close()
	} else {
		w.CloseWrite()
	}
	<-left
}

// open gives a place on the connection, and makes a new one when it is full, dead
// or not there. Nothing of a request was sent before, so trying again is safe.
func (h *holder) open() (*direct.Stream, bool, error) {
	for again := false; ; again = true {
		d, isNew := h.current()
		<-d.done
		if d.err != nil {
			return nil, false, d.err
		}
		limit := holdAnswer
		if isNew {
			limit = holdDial
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		s, err := d.link.Open(ctx)
		cancel()
		if err == nil {
			return s, true, nil
		}
		h.mu.Lock()
		h.forget(d)
		h.mu.Unlock()
		if isNew || again && !errors.Is(err, direct.ErrFull) || errors.Is(err, direct.ErrRefused) {
			return nil, true, err
		}
	}
}

// current gives the connection for new requests. All that come while it is made
// wait for the same one.
func (h *holder) current() (d *dialed, isNew bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last != nil {
		return h.last, false
	}
	d = &dialed{done: make(chan struct{})}
	h.last = d
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), holdDial)
		defer cancel()
		d.link, d.err = h.dial(ctx)
		close(d.done)
		if d.err != nil {
			h.mu.Lock()
			h.forget(d)
			h.mu.Unlock()
		}
	}()
	return d, true
}

// forget takes no new requests on this connection. Those that run go on. The
// caller has the lock.
func (h *holder) forget(d *dialed) {
	if h.last == d {
		h.last = nil
	}
	select {
	case <-d.done:
		if d.link != nil {
			d.link.Retire()
		}
	default:
	}
}
