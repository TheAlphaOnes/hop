package client

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

type anyone struct{}

func (anyone) Enter(net.Addr) (func(), bool) { return func() {}, true }
func (anyone) Refused(net.Addr)              {}
func (anyone) Waiting() int                  { return 0 }

func newKey(t *testing.T) (ed25519.PrivateKey, string) {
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

// silentTCP takes connections on a port and says first what it is told to.
func silentTCP(t *testing.T, say []byte) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
			if say != nil {
				c.Read(make([]byte, 4096))
				c.Write(say)
			}
		}
	}()
	return l
}

// slow passes UDP on to a server, and its answers back late.
func slow(t *testing.T, listen, server string, delay time.Duration) {
	t.Helper()
	front, err := net.ListenPacket("udp", listen)
	if err != nil {
		t.Skip("the port is taken:", err)
	}
	back, err := net.Dial("udp", server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { front.Close(); back.Close() })
	from := make(chan net.Addr, 1)
	go func() {
		b := make([]byte, 2048)
		for first := true; ; first = false {
			n, a, err := front.ReadFrom(b)
			if err != nil {
				return
			}
			if first {
				from <- a
			}
			back.Write(b[:n])
		}
	}()
	go func() {
		client := <-from
		for {
			b := make([]byte, 2048)
			n, err := back.Read(b)
			if err != nil {
				return
			}
			time.AfterFunc(delay, func() { front.WriteTo(b[:n], client) })
		}
	}()
}

// A wrong key must be told, also when it shows only after TCP has started too.
func TestASlowWrongKeyIsStillTold(t *testing.T) {
	t.Setenv("HOP_TRANSPORT", "auto")
	machine, _ := newKey(t)
	me, _ := newKey(t)
	_, expected := newKey(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server, _, err := direct.ListenQUIC(ctx, "127.0.0.1:0", machine, func(string) error { return nil }, anyone{}, func(w *direct.Stream, _ string) { w.Close() })
	if err != nil {
		t.Fatal(err)
	}
	address := silentTCP(t, nil).Addr().String()
	slow(t, address, server.String(), 2*raceStagger)
	_, proven, err := welcomed(context.Background(), address, expected, me)
	if proven || !errors.Is(err, direct.ErrOtherKey) {
		t.Fatal(proven, err)
	}
}

// A no from somebody who did not prove to be the machine counts for nothing.
func TestARefusalWithoutProofIsNone(t *testing.T) {
	t.Setenv("HOP_TRANSPORT", "auto")
	me, _ := newKey(t)
	_, hostKey := newKey(t)
	alert := []byte{21, 3, 3, 0, 2, 2, 42} // bad_certificate, as anybody can send it
	address := silentTCP(t, alert).Addr().String()
	_, proven, err := welcomed(context.Background(), address, hostKey, me)
	if proven || err == nil || !refusedByPeer(err) {
		t.Fatal(proven, err)
	}
	if p := directProblem("box", proven, err); p.Code == proto.NoAccess {
		t.Fatal("somebody else can say that the access is gone:", p)
	}
}

// A TCP that fails at once must not leave one waiting for UDP that never answers.
func TestAFailureDoesNotWaitForQUIC(t *testing.T) {
	t.Setenv("HOP_TRANSPORT", "auto")
	me, _ := newKey(t)
	_, hostKey := newKey(t)
	address := silentTCP(t, []byte("nothing of hop")).Addr().String()
	start := time.Now()
	if _, proven, err := welcomed(context.Background(), address, hostKey, me); proven || err == nil {
		t.Fatal(proven, err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatal("it took", took)
	}
}

// A network can refuse TCP and let UDP through. Then auto must wait for QUIC.
func TestARefusedTCPDoesNotEndQUIC(t *testing.T) {
	t.Setenv("HOP_TRANSPORT", "auto")
	machine, hostKey := newKey(t)
	me, _ := newKey(t)
	server, stop, err := direct.ListenQUIC(context.Background(), "127.0.0.1:0", machine, func(string) error { return nil }, anyone{}, func(w *direct.Stream, _ string) {
		w.Welcome()
		w.Gone()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	closed := silentTCP(t, nil)
	address := closed.Addr().String()
	closed.Close()
	slow(t, address, server.String(), raceStagger) // so TCP has failed before QUIC is done
	w, proven, err := welcomed(context.Background(), address, hostKey, me)
	if err != nil || !proven {
		t.Fatal(proven, err)
	}
	w.Close()
}
