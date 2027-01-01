package direct

// The same link over QUIC: the same keys, pinned the same way, and the same
// gate behind it. One connection carries one request, as with TCP.

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

func init() {
	// quic-go wants UDP buffers of 7 MiB and says on stderr, once, when it can't
	// get them. Most systems can't: Ubuntu's rmem_max is 208 KiB. The line starts
	// with "failed" for a command that worked, and lands in whatever reads the
	// command's output. Who wants to see it can set the variable to false.
	if _, set := os.LookupEnv("QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING"); !set {
		os.Setenv("QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING", "true")
	}
}

// protocolQUIC differs from that of TCP, so that neither is mistaken for the other.
const protocolQUIC = "hop/2"

// manyStrangers is from where on a sender must prove its address first, which
// costs a round trip, so that forged addresses can't fill the places.
const manyStrangers = 32

// silenceQUIC is shorter than with TCP, where the system of a client that is killed
// says so at once. Over UDP nobody does, and what it ran should not go on for long.
const silenceQUIC = 15 * time.Second

func quicConfig() *quic.Config {
	// No 0-RTT: a request that starts something must not be sent twice.
	// quic-go gives a handshake twice its idle timeout.
	return &quic.Config{HandshakeIdleTimeout: greetTime / 2, MaxIdleTimeout: silenceQUIC, KeepAlivePeriod: silenceQUIC / 3,
		MaxIncomingStreams: 1, MaxIncomingUniStreams: -1}
}

// Stream is a request and its answer. It is its own QUIC connection.
type Stream struct {
	mu   sync.Mutex // quic-go wants no Close while a Write runs
	s    *quic.Stream
	conn *quic.Conn
}

func (w *Stream) Read(p []byte) (int, error) { return w.s.Read(p) }

func (w *Stream) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.s.Write(p)
}

func (w *Stream) CloseWrite() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.s.Close()
}

// Close ends both directions at once, and so also a Write that hangs.
func (w *Stream) Close() error { return w.conn.CloseWithError(0, "") }

// Welcome tells a client that it is let in.
func (w *Stream) Welcome() error {
	_, err := w.s.Write([]byte{0, 0})
	return err
}

// Gone waits, after the end of the data, until the other side leaves. Closing
// the connection before that could drop bytes that are still on their way. There
// is no limit: what runs can send for hours after the other side ended its input,
// and a peer that died is noticed by the idle timeout.
func (w *Stream) Gone() { <-w.conn.Context().Done() }

// ConnectQUIC gives a connection over UDP to the hop with this key. It returns
// when the machine has let this computer in, or says why it did not. proven says
// that the other side showed it holds the key: a refusal before that can come
// from anybody on the way.
func ConnectQUIC(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (w *Stream, proven bool, err error) {
	conf, err := clientConfig(protocolQUIC, hostKey, key)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, greetTime)
	defer cancel()
	conn, err := quic.DialAddr(ctx, address, conf, quicConfig())
	if err != nil {
		return nil, false, err
	}
	fail := func(err error) (*Stream, bool, error) {
		conn.CloseWithError(0, "")
		return nil, true, err
	}
	s, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return fail(err)
	}
	// The other side learns of a stream only from its first byte.
	stop := context.AfterFunc(ctx, func() { conn.CloseWithError(0, "") })
	var hello [2]byte
	if _, err = s.Write([]byte{0}); err == nil {
		_, err = io.ReadFull(s, hello[:])
	}
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return fail(err)
	}
	if hello != [2]byte{} {
		return fail(errors.New("it did not answer like hop"))
	}
	return &Stream{s: s, conn: conn}, true, nil
}

// Guard counts who has not yet proven anything, as the TCP side does.
type Guard interface {
	Enter(from net.Addr) (known func(), ok bool) // ok is false when there is no room
	Refused(from net.Addr)
	Waiting() int
}

type knownKey struct{}

// ListenQUIC lets in who proves to have a key that is known, and gives each to
// serve, until ctx ends. serve owns the stream. stop tells every connection that
// it ends: without that, the other sides would wait for the idle timeout.
func ListenQUIC(ctx context.Context, listen string, key ed25519.PrivateKey, known func(key string) error, guard Guard, serve func(w *Stream, key string)) (at net.Addr, stop func(), err error) {
	conf, err := serverConfig(protocolQUIC, key, known)
	if err != nil {
		return nil, nil, err
	}
	addr, err := net.ResolveUDPAddr("udp", listen)
	if err != nil {
		return nil, nil, err
	}
	udp, err := net.ListenUDP("udp", addr)
	if err != nil {
		return nil, nil, err
	}
	t := &quic.Transport{Conn: udp,
		VerifySourceAddress: func(net.Addr) bool { return guard.Waiting() >= manyStrangers },
		ConnContext: func(c context.Context, info *quic.ClientInfo) (context.Context, error) {
			leave, ok := guard.Enter(info.RemoteAddr)
			if !ok {
				return nil, errors.New("too many")
			}
			// This context ends when the handshake fails, or later the connection.
			accepted := make(chan struct{})
			context.AfterFunc(c, func() {
				select {
				case <-accepted:
				default:
					leave()
					if refused(context.Cause(c)) {
						guard.Refused(info.RemoteAddr)
					}
				}
			})
			return context.WithValue(c, knownKey{}, func() { close(accepted); leave() }), nil
		}}
	l, err := t.Listen(conf, quicConfig())
	if err != nil {
		udp.Close()
		return nil, nil, err
	}
	var mu sync.Mutex
	live := map[*quic.Conn]bool{}
	stop = sync.OnceFunc(func() {
		l.Close()
		mu.Lock()
		for conn := range live {
			conn.CloseWithError(0, "")
		}
		mu.Unlock()
		t.Close()
		udp.Close()
	})
	context.AfterFunc(ctx, stop)
	go func() {
		for {
			conn, err := l.Accept(ctx)
			if err != nil {
				return
			}
			mu.Lock()
			live[conn] = true
			mu.Unlock()
			context.AfterFunc(conn.Context(), func() {
				mu.Lock()
				delete(live, conn)
				mu.Unlock()
			})
			go greetQUIC(ctx, conn, serve)
		}
	}()
	return udp.LocalAddr(), stop, nil
}

// refused says whether the machine turned the other side away in TLS: an unknown
// key, or another protocol. A handshake that just stops is not counted, because
// the slower try of a client ends like that, without a word.
func refused(why error) bool {
	var broke *quic.TransportError
	return errors.As(why, &broke) && !broke.Remote && broke.ErrorCode.IsCryptoError()
}

func greetQUIC(ctx context.Context, conn *quic.Conn, serve func(*Stream, string)) {
	known, _ := conn.Context().Value(knownKey{}).(func())
	defer conn.CloseWithError(0, "")
	ctx, cancel := context.WithTimeout(ctx, greetTime)
	defer cancel()
	s, err := conn.AcceptStream(ctx)
	if err != nil {
		return // the guard counts it, as the connection ends
	}
	var hello [1]byte
	s.SetReadDeadline(time.Now().Add(greetTime))
	if _, err := io.ReadFull(s, hello[:]); err != nil || hello[0] != 0 {
		return
	}
	s.SetReadDeadline(time.Time{})
	key, err := keyOf(conn.ConnectionState().TLS, protocolQUIC)
	if err != nil {
		return
	}
	if known != nil {
		known()
	}
	serve(&Stream{s: s, conn: conn}, key)
}
