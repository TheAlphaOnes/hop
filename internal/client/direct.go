package client

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// dialDirect never fails by itself: like with ssh, close tells what was wrong.
func dialDirect(ctx context.Context, t Target, req proto.Request) (*link, error) {
	key, err := keys.ReadPrivateKey(t.key)
	if err != nil {
		return nil, err
	}
	hostKey, err := pinnedKey(t)
	if err != nil {
		return nil, err
	}
	l := &link{target: t, out: bufio.NewReader(strings.NewReader(""))}
	var w *direct.Conn
	if len(t.Also) > 0 {
		w, l.failed = raceDirect(ctx, t, hostKey, key)
	} else if w, _, err = welcomed(ctx, t.Addresses()[0], hostKey, key); err != nil {
		l.failed = directProblem(t.Name, err)
	}
	if l.failed != nil {
		return l, nil
	}
	stop := context.AfterFunc(ctx, func() { w.Close() })
	l.wire, l.in, l.out = w, wireInput{w}, bufio.NewReaderSize(w, 64<<10)
	l.done = func() { stop(); w.Close() }
	req.V, req.Machine = proto.Version, ""
	(&proto.Lines{W: w}).Send(req) // a failure shows when reading
	return l, nil
}

// pinnedKey is the key that the machine had at the pairing, from the file for ssh.
func pinnedKey(t Target) (string, error) {
	host, err := os.ReadFile(t.hostFile)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(host))
	if len(fields) != 3 {
		return "", fmt.Errorf("%s is damaged", t.hostFile)
	}
	return fields[2], nil
}

// welcomed gives a connection to the machine that lets this computer in. proven
// says that the other side holds the key of the machine, also when it failed.
func welcomed(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (w *direct.Conn, proven bool, err error) {
	if w, err = direct.Connect(ctx, address, hostKey, key); err != nil {
		return nil, false, err
	}
	stop := context.AfterFunc(ctx, func() { w.Close() })
	err = w.AwaitWelcome()
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		w.Close()
		return nil, true, err
	}
	return w, true, nil
}

// wireInput ends only one direction when it is closed.
type wireInput struct{ *direct.Conn }

func (w wireInput) Close() error { return w.CloseWrite() }

// refusedByPeer says whether the other side ended the handshake with a reason.
func refusedByPeer(err error) bool {
	var remote *net.OpError
	return errors.As(err, &remote) && remote.Op == "remote error"
}

func directProblem(name string, err error) *proto.Problem {
	switch {
	case errors.Is(err, direct.ErrOtherKey):
		return proto.NewProblem(proto.WrongHost, "can't talk to %s: it has another key than when you paired it. If the machine was not set up again, somebody may be in between", name)
	case refusedByPeer(err):
		return proto.NewProblem(proto.NoAccess, "can't talk to %s: it doesn't accept this computer any more", name)
	case errors.Is(err, errRefused):
		return proto.NewProblem(proto.Unreachable, "can't talk to %s: hop doesn't listen there; run `hop serve` on it", name)
	}
	return proto.NewProblem(proto.Unreachable, "can't talk to %s: %v", name, err)
}
