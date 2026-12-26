// Package direct is the connection between two hops without SSH. TLS 1.3 of Go
// encrypts, and each side knows the exact key of the other from the pairing.
// There are no certificates to buy or to trust, and no passwords.
package direct

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// Conn carries bytes in pieces with their length, so that there is room for a
// sign of life (length 0) and for an end of one direction (wireEOF).
type Conn struct {
	net.Conn
	mu     sync.Mutex // of writing
	r      *bufio.Reader
	rest   int
	eof    bool
	closed chan struct{}
	once   sync.Once
}

func NewConn(c net.Conn) *Conn {
	w := &Conn{Conn: c, r: bufio.NewReaderSize(c, wireChunk+2), closed: make(chan struct{})}
	go func() {
		t := time.NewTicker(proto.PingEvery)
		defer t.Stop()
		for {
			select {
			case <-w.closed:
				return
			case <-t.C:
				if w.mark(0) != nil {
					w.Close()
					return
				}
			}
		}
	}()
	return w
}

func (w *Conn) mark(n uint16) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.Conn.Write(binary.BigEndian.AppendUint16(nil, n))
	return err
}

func (w *Conn) Write(p []byte) (int, error) {
	done := 0
	for len(p) > 0 {
		n := min(len(p), wireChunk)
		w.mu.Lock()
		_, err := w.Conn.Write(append(binary.BigEndian.AppendUint16(make([]byte, 0, n+2), uint16(n)), p[:n]...))
		w.mu.Unlock()
		if err != nil {
			return done, err
		}
		p, done = p[n:], done+n
	}
	return done, nil
}

func (w *Conn) header() (int, error) {
	w.Conn.SetReadDeadline(time.Now().Add(silence))
	var b [2]byte
	if _, err := io.ReadFull(w.r, b[:]); err != nil {
		if err == io.EOF { // without the sign for it, this is a lost connection
			err = io.ErrUnexpectedEOF
		}
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(b[:]))
	if n > wireChunk && n != wireEOF {
		return 0, errors.New("bad data")
	}
	return n, nil
}

func (w *Conn) Read(p []byte) (int, error) {
	for w.rest == 0 {
		if w.eof {
			return 0, io.EOF
		}
		n, err := w.header()
		if err != nil {
			return 0, err
		}
		if n == wireEOF {
			w.eof = true
			continue
		}
		w.rest = n
	}
	w.Conn.SetReadDeadline(time.Now().Add(silence))
	n, err := w.r.Read(p[:min(len(p), w.rest)])
	w.rest -= n
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// Gone waits, after the end of the data, until the other side leaves.
func (w *Conn) Gone() {
	for w.eof {
		if n, err := w.header(); err != nil || n != 0 {
			return
		}
	}
}

// Welcome tells a client that it is let in. TLS alone does not: a client can
// think that it is connected before the machine has looked at its key.
func (w *Conn) Welcome() error { return w.mark(0) }

// AwaitWelcome gives the reason when the machine did not let this one in.
func (w *Conn) AwaitWelcome() error {
	w.Conn.SetReadDeadline(time.Now().Add(GreetTime))
	var hello [2]byte
	if _, err := io.ReadFull(w.r, hello[:]); err != nil {
		return err
	}
	if hello != [2]byte{} {
		return errors.New("it did not answer like hop")
	}
	return nil
}

func (w *Conn) CloseWrite() error { return w.mark(wireEOF) }

func (w *Conn) Close() error {
	w.once.Do(func() { close(w.closed) })
	return w.Conn.Close()
}
