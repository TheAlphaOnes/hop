//go:build linux || darwin

package machine

import (
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// mayReachPorts holds for seeing the ports and for going to one. With the whole
// network, the sandbox could do this too.
func (c *visit) mayReachPorts() error {
	if c.grant.Mode != ModeFull && (c.grant.Mode == ModeRead || !c.grant.Network) {
		return proto.NewProblem(proto.Forbidden, "this computer may not reach the ports of this machine; its owner can run `hop mode full`, or `hop network all`, on it")
	}
	return nil
}

// ports lists what listens here. The port of hop serve is left out, because it is
// only for hop.
func (c *visit) ports(proto.Request) error {
	if err := c.mayReachPorts(); err != nil {
		return err
	}
	all, err := procs.Listening()
	if err != nil {
		return err
	}
	if serve := servingPID(); serve != 0 {
		all = slices.DeleteFunc(all, func(p proto.Port) bool { return p.PID == serve })
	}
	return proto.SendOK(c.out, map[string]any{"ports": all})
}

// connect joins the connection with a port of this machine, after one line that
// says that it worked. Only its own address: hop is no way into the network around.
func (c *visit) connect(req proto.Request) error {
	if err := c.mayReachPorts(); err != nil {
		return err
	}
	if req.Port < 1 || req.Port > 65535 {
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
