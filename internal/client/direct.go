package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"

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
	host, err := os.ReadFile(t.hostFile)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(host))
	if len(fields) != 3 {
		return nil, fmt.Errorf("%s is damaged", t.hostFile)
	}
	l := &link{target: t, out: bufio.NewReader(strings.NewReader(""))}
	w, err := direct.Connect(ctx, net.JoinHostPort(t.Address, strconv.Itoa(t.Port)), fields[2], key)
	if err == nil {
		if err = w.AwaitWelcome(); err != nil {
			w.Close()
		}
	}
	if err != nil {
		l.failed = directProblem(t.Name, err)
		return l, nil
	}
	stop := context.AfterFunc(ctx, func() { w.Close() })
	l.wire, l.in, l.out = w, wireInput{w}, bufio.NewReaderSize(w, 64<<10)
	l.done = func() { stop(); w.Close() }
	req.V, req.Machine = proto.Version, ""
	(&proto.Lines{W: w}).Send(req) // a failure shows when reading
	return l, nil
}

// wireInput ends only one direction when it is closed.
type wireInput struct{ *direct.Conn }

func (w wireInput) Close() error { return w.CloseWrite() }

func directProblem(name string, err error) *proto.Problem {
	var remote *net.OpError
	switch {
	case errors.Is(err, direct.ErrOtherKey):
		return proto.NewProblem(proto.WrongHost, "can't talk to %s: it has another key than when you paired it. If the machine was not set up again, somebody may be in between", name)
	case errors.As(err, &remote) && remote.Op == "remote error":
		return proto.NewProblem(proto.NoAccess, "can't talk to %s: it doesn't accept this computer any more", name)
	case errors.Is(err, syscall.ECONNREFUSED):
		return proto.NewProblem(proto.Unreachable, "can't talk to %s: hop doesn't listen there; run `hop serve` on it", name)
	}
	return proto.NewProblem(proto.Unreachable, "can't talk to %s: %v", name, err)
}
