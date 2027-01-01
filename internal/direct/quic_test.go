package direct

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/TheAlphaOnes/hop/internal/keys"
)

type guard struct {
	waiting, refused atomic.Int32
	full             atomic.Bool
}

func (g *guard) Enter(net.Addr) (func(), bool) {
	if g.full.Load() {
		return nil, false
	}
	g.waiting.Add(1)
	var left atomic.Bool
	return func() {
		if !left.Swap(true) {
			g.waiting.Add(-1)
		}
	}, true
}
func (g *guard) Refused(net.Addr) { g.refused.Add(1) }
func (g *guard) Waiting() int     { return int(g.waiting.Load()) }

func key(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	text, err := keys.PublicText(pub)
	if err != nil {
		t.Fatal(err)
	}
	return priv, text
}

// machine listens, lets in only friend, and echoes. served counts who reached it.
func machine(t *testing.T, friend string) (address, hostKey string, g *guard, served *atomic.Int32) {
	t.Helper()
	priv, hostKey := key(t)
	g, served = &guard{}, &atomic.Int32{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a, _, err := ListenQUIC(ctx, "127.0.0.1:0", priv, func(k string) error {
		if k != friend {
			return errors.New("unknown key")
		}
		return nil
	}, g, func(w *Stream, _ string) {
		defer w.Close()
		served.Add(1)
		if w.Welcome() != nil {
			return
		}
		io.Copy(w, w)
		w.CloseWrite()
		w.Gone()
	})
	if err != nil {
		t.Fatal(err)
	}
	return a.String(), hostKey, g, served
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("never:", what)
}

func TestQUICNoByteIsLost(t *testing.T) {
	friend, text := key(t)
	address, hostKey, g, _ := machine(t, text)
	w, _, err := ConnectQUIC(context.Background(), address, hostKey, friend)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	sent := make([]byte, 8<<20) // more than the windows of flow control
	rand.Read(sent)
	go func() {
		w.Write(sent)
		w.CloseWrite()
	}()
	got, err := io.ReadAll(w)
	if err != nil || string(got) != string(sent) {
		t.Fatalf("%d of %d bytes, %v", len(got), len(sent), err)
	}
	if n := g.waiting.Load(); n != 0 {
		t.Fatal(n, "still counted as strangers")
	}
}

func TestQUICRefuses(t *testing.T) {
	friend, text := key(t)
	address, hostKey, g, served := machine(t, text)

	stranger, _ := key(t)
	if w, proven, err := ConnectQUIC(context.Background(), address, hostKey, stranger); err == nil {
		w.Close()
		t.Fatal("a stranger got in")
	} else if te := (*quic.TransportError)(nil); !proven || !errors.As(err, &te) || !te.Remote || !te.ErrorCode.IsCryptoError() {
		t.Fatal("not told as a refusal:", err)
	}
	waitFor(t, "the stranger is counted and gone", func() bool { return g.refused.Load() == 1 && g.waiting.Load() == 0 })

	// One that hangs up in the middle, like the slower try of a race, is no refusal.
	early, stopEarly := context.WithCancel(context.Background())
	conf, err := clientConfig(protocolQUIC, hostKey, friend)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := quic.DialAddr(early, address, conf, quicConfig()); err == nil {
		c.CloseWithError(0, "")
	}
	stopEarly()
	waitFor(t, "it is gone", func() bool { return g.waiting.Load() == 0 })
	if n := g.refused.Load(); n != 1 {
		t.Fatal("counted as refused:", n)
	}

	_, other := key(t)
	if _, proven, err := ConnectQUIC(context.Background(), address, other, friend); proven || !errors.Is(err, ErrOtherKey) {
		t.Fatal("another key of the machine:", err)
	}

	// Without a certificate, and with the name of the protocol of TCP.
	for _, conf := range []*tls.Config{
		{InsecureSkipVerify: true, NextProtos: []string{protocolQUIC}},
		{InsecureSkipVerify: true, NextProtos: []string{protocol}},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		c, err := quic.DialAddr(ctx, address, conf, quicConfig())
		if err == nil { // TLS 1.3 lets a client finish before it is judged
			if s, err := c.AcceptStream(ctx); err == nil {
				t.Fatal("got a stream", s.StreamID())
			}
			c.CloseWithError(0, "")
		}
		cancel()
	}

	g.full.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := ConnectQUIC(ctx, address, hostKey, friend); err == nil {
		t.Fatal("got in although there was no place")
	}
	if n := served.Load(); n != 0 {
		t.Fatal(n, "reached the machine")
	}
}

func TestQUICStopIsToldAtOnce(t *testing.T) {
	priv, hostKey := key(t)
	friend, _ := key(t)
	_, stop, err := ListenQUIC(context.Background(), "127.0.0.1:47123", priv, func(string) error { return nil }, &guard{}, func(w *Stream, _ string) {
		w.Welcome()
		w.Gone()
	})
	if err != nil {
		t.Skip("the port is taken:", err)
	}
	w, _, err := ConnectQUIC(context.Background(), "127.0.0.1:47123", hostKey, friend)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ended := make(chan error, 1)
	go func() {
		_, err := w.Read(make([]byte, 1))
		ended <- err
	}()
	stop()
	select {
	case err := <-ended:
		if err == nil || err == io.EOF {
			t.Fatal("it looks like the end of the output:", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not told")
	}
}

// A client that gives up in the middle of a handshake says nothing to the server.
// That must cost its place for a short time only, and is no refusal.
func TestQUICAGivenUpHandshake(t *testing.T) {
	friend, text := key(t)
	address, hostKey, g, _ := machine(t, text)

	front, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	back, err := net.Dial("udp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	go func() { // what the machine answers is lost
		b := make([]byte, 2048)
		for {
			n, _, err := front.ReadFrom(b)
			if err != nil {
				return
			}
			back.Write(b[:n])
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, _, err := ConnectQUIC(ctx, front.LocalAddr().String(), hostKey, friend); err == nil {
		t.Fatal("connected without an answer")
	}
	if g.waiting.Load() == 0 {
		t.Fatal("the machine saw nothing")
	}
	for start := time.Now(); g.waiting.Load() != 0; time.Sleep(100 * time.Millisecond) {
		if time.Since(start) > greetTime+2*time.Second {
			t.Fatal("the place is still taken")
		}
	}
	if n := g.refused.Load(); n != 0 {
		t.Fatal("counted as refused:", n)
	}
}

// Many requests share one connection, and each gets its own answer.
func TestQUICManyRequests(t *testing.T) {
	friend, text := key(t)
	address, hostKey, _, served := machine(t, text)
	ctx := context.Background()
	l, err := DialQUIC(ctx, address, hostKey, friend)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var all sync.WaitGroup
	for i := range maxRequests {
		all.Go(func() {
			w, err := l.Open(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			defer w.Close()
			sent := bytes.Repeat([]byte{byte(i)}, 300<<10)
			go func() { w.Write(sent); w.CloseWrite() }()
			if got, err := io.ReadAll(w); err != nil || !bytes.Equal(got, sent) {
				t.Errorf("request %d: %d of %d bytes, %v", i, len(got), len(sent), err)
			}
		})
	}
	all.Wait()
	if n := served.Load(); n != maxRequests {
		t.Fatal(n, "were served")
	}
	l.Retire()
	<-l.Done()
}

// A client that begins requests and leaves at once must not have more of them
// running on the machine than the limit.
func TestQUICLimitHoldsForWhoLeaves(t *testing.T) {
	priv, hostKey := key(t)
	friend, _ := key(t)
	var running, most atomic.Int32
	release := make(chan struct{})
	a, stop, err := ListenQUIC(context.Background(), "127.0.0.1:0", priv, func(string) error { return nil }, &guard{}, func(w *Stream, _ string) {
		n := running.Add(1)
		defer running.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		w.Welcome()
		<-release // a gate that needs time to end
		w.Gone()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	l, err := DialQUIC(context.Background(), a.String(), hostKey, friend)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	open := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		w, err := l.Open(ctx)
		if err == nil {
			w.Close()
		}
		return err
	}
	for range maxRequests {
		if err := open(); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond) // for a new place, if the machine gave one
	if err := open(); !errors.Is(err, ErrFull) {
		t.Fatal("one more got in:", err)
	}
	close(release)
	waitFor(t, "there is room again", func() bool { return open() == nil })
	if n := most.Load(); n > maxRequests {
		t.Fatal(n, "ran at once")
	}
}

// Who loses the access gets nothing more on a connection that is open.
func TestQUICAsksAgainForEachRequest(t *testing.T) {
	priv, hostKey := key(t)
	friend, _ := key(t)
	var gone atomic.Bool
	var served atomic.Int32
	a, stop, err := ListenQUIC(context.Background(), "127.0.0.1:0", priv, func(string) error {
		if gone.Load() {
			return errors.New("unknown key")
		}
		return nil
	}, &guard{}, func(w *Stream, _ string) { served.Add(1); w.Welcome(); w.Gone() })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	l, err := DialQUIC(context.Background(), a.String(), hostKey, friend)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	w, err := l.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	gone.Store(true)
	if _, err := l.Open(context.Background()); !errors.Is(err, ErrRefused) {
		t.Fatal("not told as a refusal:", err)
	}
	if n := served.Load(); n != 1 {
		t.Fatal(n, "were served")
	}
	select {
	case <-l.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the connection stays")
	}
}
