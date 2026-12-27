package client

import (
	"context"
	"io"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// Pipe is a connection to a port of a machine.
type Pipe struct{ l *link }

func (p Pipe) Read(b []byte) (int, error)  { return p.l.out.Read(b) }
func (p Pipe) Write(b []byte) (int, error) { return p.l.in.Write(b) }

// CloseWrite tells the other side that no more comes from here.
func (p Pipe) CloseWrite() error { return p.l.in.Close() }

func (p Pipe) Close() { p.l.close() }

// Connect goes to a port on the machine itself.
func Connect(ctx context.Context, t Target, port int) (Pipe, error) {
	l, err := dial(ctx, t, proto.Request{Op: "connect", Port: port})
	if err != nil {
		return Pipe{}, err
	}
	f, err := l.read()
	if err != nil {
		return Pipe{}, l.close()
	}
	if f.Error != nil {
		l.close()
		return Pipe{}, f.Error
	}
	return Pipe{l}, nil
}

// Join passes all on between a connection here and a port there, until one side is done.
func Join(here io.ReadWriteCloser, there Pipe) {
	go func() {
		io.Copy(there, here)
		there.CloseWrite()
	}()
	io.Copy(here, there)
	here.Close()
	there.Close()
}
