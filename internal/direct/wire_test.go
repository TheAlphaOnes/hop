package direct

import (
	"bytes"
	"io"
	"net"
	"testing"
)

func TestWire(t *testing.T) {
	a, b := net.Pipe()
	x, y := NewConn(a), NewConn(b)
	defer x.Close()
	defer y.Close()
	data := bytes.Repeat([]byte("0123456789"), 20000)
	go func() {
		x.mark(0)
		x.Write(data)
		x.mark(0)
		x.CloseWrite()
	}()
	got, err := io.ReadAll(y)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	go func() { y.Write([]byte("back")); y.Close() }() // no end, so it is a loss
	if got, err := io.ReadAll(x); string(got) != "back" || err == nil {
		t.Fatalf("%q %v", got, err)
	}
	c, d := net.Pipe()
	z := NewConn(c)
	defer z.Close()
	go d.Write([]byte{0xf0, 0x00})
	if _, err := z.Read(make([]byte, 1)); err == nil {
		t.Fatal("too long a piece is taken")
	}
}
