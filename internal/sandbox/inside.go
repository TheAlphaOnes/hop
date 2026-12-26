package sandbox

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// RunInside is the first program in a Linux sandbox that has a proxy. It opens
// a port there, leaves a copy of itself to serve it, and becomes the command.
func RunInside(args []string) error {
	if len(args) == 1 && args[0] == "--serve" {
		l, err := net.FileListener(os.NewFile(3, "port"))
		if err != nil {
			return err
		}
		for {
			c, err := l.Accept()
			if err != nil {
				return err
			}
			go func() {
				defer c.Close()
				if out, err := net.Dial("unix", insideDoor); err == nil {
					defer out.Close()
					splice(c, c, out)
				}
			}()
		}
	}
	if len(args) == 0 {
		return errors.New("there is no command")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port, err := l.(*net.TCPListener).File() // a copy, that outlives this program
	if err != nil {
		return err
	}
	server := exec.Command(insideHop, "inside", "--serve")
	server.ExtraFiles = []*os.File{port}
	server.Env = []string{}
	server.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // signals are for the command
	if err := server.Start(); err != nil {
		return err
	}
	addr := l.Addr().String()
	put := func(list []string) []string {
		out := make([]string, len(list))
		for i, s := range list {
			out[i] = strings.ReplaceAll(s, ProxyLater, addr)
		}
		return out
	}
	args = put(args)
	program := args[0]
	if !strings.Contains(program, "/") {
		if program, err = exec.LookPath(program); err != nil {
			return err
		}
	}
	return syscall.Exec(program, args, put(os.Environ()))
}
