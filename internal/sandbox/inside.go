//go:build linux || darwin

package sandbox

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"os/signal"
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
		return forward(l, insideDoor)
	}
	if len(args) > 2 && args[0] == "--init" {
		return runInit(args[1], args[2:])
	}
	if len(args) > 1 && args[0] == "--tty" {
		return inForeground(args[1:])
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
	args = putProxy(args, l.Addr().String())
	program, err := findProgram(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(program, args, putProxy(os.Environ(), l.Addr().String()))
}

// inForeground runs the command as the program in front of the terminal. Without
// this, it would be in one group with bubblewrap, and ctrl+c would end that.
func inForeground(args []string) error {
	// A signal for the command can arrive here, so it goes on to its group. Not
	// signal.Ignore: the command would ignore them too.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	program, err := findProgram(args[0])
	if err != nil {
		return err
	}
	p, err := os.StartProcess(program, args, &os.ProcAttr{Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		Sys: &syscall.SysProcAttr{Foreground: true, Ctty: 0}})
	if err != nil {
		return err
	}
	go func() {
		for s := range signals {
			syscall.Kill(-p.Pid, s.(syscall.Signal))
		}
	}()
	for {
		var st syscall.WaitStatus
		_, err := syscall.Wait4(p.Pid, &st, syscall.WUNTRACED, nil)
		switch {
		case err == syscall.EINTR:
		case err != nil:
			return err
		case st.Stopped(): // no shell is here that could let it go on
			syscall.Kill(-p.Pid, syscall.SIGCONT)
		case st.Signaled():
			os.Exit(128 + int(st.Signal()))
		default:
			os.Exit(st.ExitStatus())
		}
	}
}

// forward brings each connection to the proxy, which listens at a socket.
func forward(l net.Listener, door string) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			if out, err := net.Dial("unix", door); err == nil {
				defer out.Close()
				splice(c, c, out)
			}
		}()
	}
}

// putProxy fills in the address of the proxy, once it is known.
func putProxy(list []string, addr string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = strings.ReplaceAll(s, ProxyLater, addr)
	}
	return out
}

func findProgram(name string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	return exec.LookPath(name)
}
