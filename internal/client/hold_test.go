//go:build !windows

package client

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// counter counts the greetings, one for each connection.
type counter struct {
	anyone
	greeted atomic.Int32
}

func (c *counter) Enter(net.Addr) (func(), bool) { c.greeted.Add(1); return func() {}, true }

// holding runs hop hold in this process, for a machine that echoes.
func holding(t *testing.T, address, hostKey string, key ed25519.PrivateKey) (path string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hop") // the path of a socket has to be short
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { defer close(ended); hold(l, path, address, hostKey, key) }()
	t.Cleanup(func() { l.Close(); <-ended; os.RemoveAll(dir) })
	return path
}

func knock(t *testing.T, path string) (heldWire, holdReply) {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	w := heldWire{Conn: direct.NewConn(c)}
	w.r = bufio.NewReader(w.Conn)
	t.Cleanup(func() { w.Close() })
	line, err := proto.ReadLine(w.r)
	var r holdReply
	if err != nil || json.Unmarshal(line, &r) != nil {
		t.Fatalf("%v %q", err, line)
	}
	return w, r
}

func TestHoldSharesOneConnection(t *testing.T) {
	machine, hostKey := newKey(t)
	me, _ := newKey(t)
	var c counter
	var running atomic.Int32
	server, stop, err := direct.ListenQUIC(context.Background(), "127.0.0.1:0", machine, func(string) error { return nil }, &c, func(w *direct.Stream, _ string) {
		running.Add(1)
		defer running.Add(-1)
		w.Welcome()
		io.Copy(w, w)
		w.CloseWrite()
		w.Gone()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	path := holding(t, server.String(), hostKey, me)

	var all sync.WaitGroup
	for range 20 {
		w, r := knock(t, path)
		if !r.OK {
			t.Fatal(r)
		}
		all.Go(func() {
			go func() { w.Write(make([]byte, 1<<20)); w.CloseWrite() }()
			if got, err := io.ReadAll(w); err != nil || len(got) != 1<<20 {
				t.Error(len(got), err)
			}
			w.Close()
		})
	}
	all.Wait()
	if n := c.greeted.Load(); n != 1 {
		t.Fatal(n, "connections")
	}

	// Who is killed ends without a word, and the machine must hear it at once.
	w, _ := knock(t, path)
	soon := func(what string, n int32) {
		t.Helper()
		for start := time.Now(); running.Load() != n; time.Sleep(10 * time.Millisecond) {
			if time.Since(start) > 2*time.Second {
				t.Fatal(what, running.Load())
			}
		}
	}
	soon("not begun", 1)
	w.Conn.Conn.Close()
	soon("still running", 0)

	// When the machine ends, that must not look like the end of the output.
	w, _ = knock(t, path)
	stop()
	if _, err := io.ReadAll(w); err == nil {
		t.Fatal("a lost connection looks like the end")
	}
}

func TestHoldSaysWhy(t *testing.T) {
	machine, hostKey := newKey(t)
	me, _ := newKey(t)
	_, other := newKey(t)
	server, stop, err := direct.ListenQUIC(context.Background(), "127.0.0.1:0", machine, func(string) error { return errors.New("unknown key") }, anyone{}, func(*direct.Stream, string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if _, r := knock(t, holding(t, server.String(), hostKey, me)); r.OK || !r.Proven || directProblem("box", r.Proven, r.err()).Code != proto.NoAccess {
		t.Fatal(r)
	}
	path := holding(t, server.String(), other, me)
	if _, r := knock(t, path); r.OK || r.Proven || directProblem("box", r.Proven, r.err()).Code != proto.WrongHost {
		t.Fatal(r)
	}
	// It led nowhere, so nothing is left to hold.
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("it stays")
		}
	}
}
