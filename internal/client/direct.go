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
	"strings"
	"time"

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
	var proven bool
	if len(t.Also) > 0 {
		w, l.failed = raceDirect(ctx, t, hostKey, key)
	} else if w, proven, err = t.reach(ctx, t.Addresses()[0], hostKey, key); err != nil {
		l.failed = directProblem(t.Name, proven, err)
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

// errNoHold says that there is no hop hold to use here.
var errNoHold = errors.New("no shared connection")

// dialer greets a machine, over one transport.
type dialer func(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (wired, bool, error)

// reach gives a way for one request to the machine at this address. Over QUIC, that
// is a place on the connection that hop hold keeps, if it can.
func (t Target) reach(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (wired, bool, error) {
	return overAny(ctx, func(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (wired, bool, error) {
		w, proven, err := viaHold(ctx, t, address)
		if errors.Is(err, errNoHold) {
			return welcomedQUIC(ctx, address, hostKey, key)
		}
		return w, proven, err
	}, address, hostKey, key)
}

// welcomed is for a connection of its own to the machine.
func welcomed(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (wired, bool, error) {
	return overAny(ctx, welcomedQUIC, address, hostKey, key)
}

// quicGrace is how long QUIC still has when TCP has already failed.
const quicGrace = time.Second

// overAny gives a connection to the machine that lets this computer in. proven says
// that the other side holds the key of the machine, also when it failed.
//
// QUIC is the way. TCP comes soon after for machines with an older hop, and goes away
// in a later version. HOP_TRANSPORT takes only one of them: quic or tcp.
func overAny(ctx context.Context, overQUIC dialer, address, hostKey string, key ed25519.PrivateKey) (wired, bool, error) {
	switch os.Getenv("HOP_TRANSPORT") {
	case "quic":
		return overQUIC(ctx, address, hostKey, key)
	case "tcp":
		return welcomedTCP(ctx, address, hostKey, key)
	}
	gaveUp, giveUp := context.WithCancel(context.Background())
	defer giveUp()
	var proven [2]bool
	var failed [2]error
	over := [2]dialer{overQUIC, welcomedTCP}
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
		// The machine said no, or it has another key. A no counts only from who proved
		// to be the machine. A TCP port that is closed says nothing about UDP.
		return errors.Is(err, errRightKey) && refusedByPeer(err) || errors.Is(err, direct.ErrOtherKey)
	})
	switch {
	case err == nil:
		return w, true, nil
	case errors.Is(err, errRightKey) && refusedByPeer(err):
		return nil, true, err
	case errors.Is(err, direct.ErrOtherKey): // before what the cancelled try says
		return nil, false, err
	case proven[0] && !proven[1]: // only QUIC found the machine
		return nil, true, failed[0]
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
	return errors.Is(err, direct.ErrRefused) || errors.As(err, &remote) && remote.Op == "remote error"
}

// directProblem says what went wrong. Only who has proven to be the machine can
// say that this computer has no access any more.
func directProblem(name string, proven bool, err error) *proto.Problem {
	var late net.Error
	switch {
	case errors.Is(err, direct.ErrOtherKey):
		return proto.NewProblem(proto.WrongHost, "can't talk to %s: it has another key than when you paired it. If the machine was not set up again, somebody may be in between", name)
	case refusedByPeer(err) && proven:
		return proto.NewProblem(proto.NoAccess, "can't talk to %s: it doesn't accept this computer any more", name)
	case refusedByPeer(err):
		return proto.NewProblem(proto.Unreachable, "can't talk to %s: what answers there did not prove to be that machine", name)
	case errors.Is(err, direct.ErrSilent):
		return proto.NewProblem(proto.Unreachable, "can't talk to %s: hop doesn't listen there, or a firewall stops UDP; run `hop serve` on it, or pair again over SSH with `hop share --ssh`", name)
	case errors.Is(err, errRefused):
		return proto.NewProblem(proto.Unreachable, "can't talk to %s: hop doesn't listen there; run `hop serve` on it", name)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &late) && late.Timeout():
		return proto.NewProblem(proto.Unreachable, "can't talk to %s: no answer. See that it is on, and that its firewall lets UDP through to hop. Where that can't be, pair again over SSH: `hop share --ssh` on it", name)
	}
	return proto.NewProblem(proto.Unreachable, "can't talk to %s: %s", name, proto.Printable(err.Error())) // the machine can put text there
}
