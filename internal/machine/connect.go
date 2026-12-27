package machine

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"syscall"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// connect joins the connection with a port of this machine, after one line that
// says that it worked. Only its own address: hop is no way into the network around.
func (c *visit) connect(req proto.Request) error {
	switch {
	case c.grant.Mode != ModeFull && (c.grant.Mode == ModeRead || !c.grant.Network):
		// With the whole network, the sandbox could do this too.
		return proto.NewProblem(proto.Forbidden, "this computer may not reach the ports of this machine; its owner can run `hop mode full`, or `hop network all`, on it")
	case req.Port < 1 || req.Port > 65535:
		return proto.NewProblem(proto.BadRequest, "bad port %d", req.Port)
	}
	var to net.Conn
	var err error
	for _, host := range []string{"127.0.0.1", "::1"} { // many servers listen on only one of them
		if to, err = net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(req.Port)), 5*time.Second); err == nil {
			break
		}
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return proto.NewProblem(proto.Unavailable, "nothing listens on port %d there", req.Port)
	}
	if err != nil {
		return fmt.Errorf("can't reach port %d: %w", req.Port, err)
	}
	defer to.Close()
	if err := proto.SendOK(c.out, struct{}{}); err != nil {
		return nil
	}
	go func() {
		io.Copy(to, c.in)
		to.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(c.out.W, to)
	return nil
}
