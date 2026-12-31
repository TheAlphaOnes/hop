package client

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
	"strings"

	"github.com/quic-go/quic-go"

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
	var w wired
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

// wired is a direct link over TCP or QUIC.
type wired interface {
	io.ReadWriteCloser
	CloseWrite() error
}

// quicGrace is how long QUIC still has when TCP has already failed.
const quicGrace = time.Second

// welcomed gives a connection to the machine that lets this computer in. proven
// says that the other side holds the key of the machine, also when it failed.
//
// TCP is the default. HOP_TRANSPORT=quic takes QUIC, and auto tries QUIC first and
// TCP soon after, for networks that drop UDP and machines with an older hop. QUIC
// is not the default yet: a client that is killed says nothing over UDP, so the
// machine notices it only after the idle timeout.
func welcomed(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (wired, bool, error) {
	switch os.Getenv("HOP_TRANSPORT") {
	case "auto":
	case "quic":
		return welcomedQUIC(ctx, address, hostKey, key)
	default:
		return welcomedTCP(ctx, address, hostKey, key)
	}
	gaveUp, giveUp := context.WithCancel(context.Background())
	defer giveUp()
	var proven [2]bool
	var failed [2]error
	over := [2]func(context.Context, string, string, ed25519.PrivateKey) (wired, bool, error){welcomedQUIC, welcomedTCP}
	w, _, err := race(ctx, 2, func(ctx context.Context, i int) (wired, error) {
		if i == 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			defer cancel()
			defer context.AfterFunc(gaveUp, cancel)()
		}
		w, p, err := over[i](ctx, address, hostKey, key)
		proven[i], failed[i] = p, err
		if i == 1 && err != nil {
			time.AfterFunc(quicGrace, giveUp)
		}
		if err != nil && p {
			err = fmt.Errorf("%w: %w", errRightKey, err)
		}
		return w, err
	}, func(w wired) { w.Close() }, func(err error) bool {
		// The machine said no, it has another key, or it does not listen at all.
		// A no counts only from who proved to be the machine.
		return errors.Is(err, errRightKey) && refusedByPeer(err) || errors.Is(err, direct.ErrOtherKey) || errors.Is(err, errRefused)
	})
	switch {
	case err == nil:
		return w, true, nil
	case errors.Is(err, errRightKey) && refusedByPeer(err):
		return nil, true, err
	case errors.Is(err, direct.ErrOtherKey): // before what the cancelled try says
		return nil, false, err
	case failed[1] != nil: // TCP says best what was wrong
		return nil, proven[1], failed[1]
	}
	return nil, false, err
}

func welcomedQUIC(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (wired, bool, error) {
	w, proven, err := direct.ConnectQUIC(ctx, address, hostKey, key)
	if err != nil {
		return nil, proven, err
	}
	return w, proven, nil
}

func welcomedTCP(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (wired, bool, error) {
	w, err := direct.Connect(ctx, address, hostKey, key)
	if err != nil {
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
type wireInput struct{ wired }

func (w wireInput) Close() error { return w.CloseWrite() }

// refusedByPeer says whether the other side ended the handshake with a reason.
func refusedByPeer(err error) bool {
	var remote *net.OpError
	var overQUIC *quic.TransportError // a TLS alert from there
	return errors.As(err, &remote) && remote.Op == "remote error" ||
		errors.As(err, &overQUIC) && overQUIC.Remote && overQUIC.ErrorCode.IsCryptoError()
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
	return proto.NewProblem(proto.Unreachable, "can't talk to %s: %s", name, proto.Printable(err.Error())) // the machine can put text there
}
