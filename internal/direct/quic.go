package direct

// The same link over QUIC: the same keys, pinned the same way, and the same
// gate behind it. One connection can carry many requests, each on its own stream.

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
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

const (
	// maxRequests is how many one connection has at the same time.
	maxRequests = 64
	// unusedQUIC is how long a connection without a request may stay.
	unusedQUIC = 2 * time.Minute
)

func quicConfig() *quic.Config {
	// No 0-RTT: a request that starts something must not be sent twice.
	// quic-go gives a handshake twice its idle timeout.
	return &quic.Config{HandshakeIdleTimeout: greetTime / 2, MaxIdleTimeout: silenceQUIC, KeepAlivePeriod: silenceQUIC / 3,
		MaxIncomingStreams: maxRequests, MaxIncomingUniStreams: -1,
		// A client that leaves frees the place only when its gate is gone. Otherwise
		// it could begin and leave at once, and pile up any number of them.
		RequireStreamCreditRelease: true}
}

// What ListenQUIC says when it ends a connection.
const (
	endPlain    quic.ApplicationErrorCode = 0
	endNoAccess quic.ApplicationErrorCode = 1 // the key is not known any more
)

var (
	// ErrRefused is the no of the other side. It counts only when it is proven.
	ErrRefused = errors.New("refused")
	// ErrSilent says that nothing came back over UDP: a closed port looks the same
	// as a firewall.
	ErrSilent = errors.New("no answer over UDP")
	// ErrFull says that the connection has as many requests as it may.
	ErrFull = errors.New("too many requests on this connection")
)

// inWords adds to an error of QUIC what it means for hop.
func inWords(err error) error {
	var transport *quic.TransportError
	var app *quic.ApplicationError
	var idle *quic.IdleTimeoutError
	var greeting *quic.HandshakeTimeoutError
	switch {
	case errors.As(err, &transport) && transport.Remote && transport.ErrorCode.IsCryptoError(), // a TLS alert from there
		errors.As(err, &app) && app.Remote && app.ErrorCode == endNoAccess:
		return fmt.Errorf("%w: %w", ErrRefused, err)
	case errors.As(err, &idle), errors.As(err, &greeting):
		return fmt.Errorf("%w: %w", ErrSilent, err)
	}
	return err
}

// Stream is one request and its answer.
type Stream struct {
	mu       sync.Mutex // quic-go wants no Close while a Write runs
	s        *quic.Stream
	finished atomic.Bool // the end of what goes out is said
	left     func()      // runs once, when this side closes it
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
	w.finished.Store(true)
	return w.s.Close()
}

// Close ends both directions at once, and so also a Write that hangs. What was
// written before a CloseWrite still arrives.
func (w *Stream) Close() error {
	w.s.CancelRead(0)
	if !w.finished.Load() {
		w.s.CancelWrite(0)
	}
	if w.left != nil {
		w.left()
	}
	return nil
}

// Welcome tells a client that it is let in.
func (w *Stream) Welcome() error {
	_, err := w.s.Write([]byte{0, 0})
	return err
}

// Gone waits, after the end of the data, until the other side wants no more, or
// this side has said all. There is no limit: what runs can send for hours after the
// other side ended its input, and a peer that died is noticed by the idle timeout.
func (w *Stream) Gone() { <-w.s.Context().Done() }

// Link is a connection over QUIC that carries many requests.
type Link struct {
	conn    *quic.Conn
	mu      sync.Mutex
	open    int
	retired bool
}

// DialQUIC connects over UDP to the hop with this key. The machine may still say
// no, which shows with the first request.
func DialQUIC(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (*Link, error) {
	conf, err := clientConfig(protocolQUIC, hostKey, key)
	if err != nil {
		return nil, err
	}
	conn, err := quic.DialAddr(ctx, address, conf, quicConfig())
	if err != nil {
		return nil, inWords(err)
	}
	return &Link{conn: conn}, nil
}

// Open begins a request. It returns when the machine has let it in, or says why
// it did not. Until then, nothing of the request was sent.
func (l *Link) Open(ctx context.Context) (*Stream, error) {
	s, err := l.conn.OpenStream()
	if errors.Is(err, &quic.StreamLimitReachedError{}) {
		return nil, ErrFull
	}
	if err != nil {
		return nil, inWords(err)
	}
	l.mu.Lock()
	l.open++
	l.mu.Unlock()
	w := &Stream{s: s, left: sync.OnceFunc(l.leave)}
	stop := context.AfterFunc(ctx, func() { w.Close() })
	// The other side learns of a stream only from its first byte.
	var hello [2]byte
	if _, err = s.Write([]byte{0}); err == nil {
		_, err = io.ReadFull(s, hello[:])
	}
	if !stop() {
		err = ctx.Err()
	}
	if err == nil && hello != [2]byte{} {
		err = errors.New("it did not answer like hop")
	}
	if err != nil {
		w.Close()
		return nil, inWords(err)
	}
	return w, nil
}

func (l *Link) leave() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open--; l.retired && l.open == 0 {
		l.Close()
	}
}

// Retire closes the connection when its last request is over.
func (l *Link) Retire() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.retired = true; l.open == 0 {
		l.Close()
	}
}

// Close ends the connection, with all that is on it.
func (l *Link) Close() { l.conn.CloseWithError(endPlain, "") }

// Done is closed when the connection has ended.
func (l *Link) Done() <-chan struct{} { return l.conn.Context().Done() }

// ConnectQUIC gives a connection for a single request. proven says that the other
// side showed it holds the key: a refusal before that can come from anybody on the
// way.
func ConnectQUIC(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (w *Stream, proven bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, greetTime)
	defer cancel()
	l, err := DialQUIC(ctx, address, hostKey, key)
	if err != nil {
		return nil, false, err
	}
	w, err = l.Open(ctx)
	if err != nil {
		l.Close()
		return nil, true, err
	}
	w.left = l.Close
	return w, true, nil
}

// Guard counts who has not yet proven anything, as the TCP side does.
type Guard interface {
	Enter(from net.Addr) (known func(), ok bool) // ok is false when there is no room
	Refused(from net.Addr)
	Waiting() int
}

type knownKey struct{}

// ListenQUIC lets in who proves to have a key that is known, and gives each request
// to serve, until ctx ends. It asks known again for each one, and ends the whole
// connection when the key is not known any more. stop tells every connection that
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
			go greetQUIC(ctx, conn, known, serve)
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

func greetQUIC(ctx context.Context, conn *quic.Conn, known func(key string) error, serve func(*Stream, string)) {
	met, _ := conn.Context().Value(knownKey{}).(func())
	defer conn.CloseWithError(endPlain, "")
	first, cancel := context.WithTimeout(ctx, greetTime)
	defer cancel()
	s, err := conn.AcceptStream(first)
	if err != nil || !begins(s) {
		return // the guard counts it, as the connection ends
	}
	key, err := keyOf(conn.ConnectionState().TLS, protocolQUIC)
	if err != nil {
		return
	}
	if met != nil {
		met()
	}
	var requests sync.WaitGroup
	var running atomic.Int32
	defer requests.Wait() // what runs may still have something to say
	handle := func(s *quic.Stream, begun bool) {
		running.Add(1)
		requests.Go(func() {
			defer running.Add(-1)
			defer s.ReleaseStreamCredit()
			w := &Stream{s: s}
			defer w.Close()
			if !begun && !begins(s) {
				return
			}
			if known(key) != nil {
				conn.CloseWithError(endNoAccess, "")
				return
			}
			serve(w, key)
		})
	}
	for handle(s, true); ; handle(s, false) {
		for {
			quiet, cancel := context.WithTimeout(ctx, unusedQUIC)
			s, err = conn.AcceptStream(quiet)
			cancel()
			if err == nil {
				break
			}
			if !errors.Is(err, context.DeadlineExceeded) || running.Load() == 0 {
				return
			}
		}
	}
}

// begins waits for the byte with which a client begins a request.
func begins(s *quic.Stream) bool {
	var hello [1]byte
	s.SetReadDeadline(time.Now().Add(greetTime))
	_, err := io.ReadFull(s, hello[:])
	s.SetReadDeadline(time.Time{})
	return err == nil && hello[0] == 0
}
