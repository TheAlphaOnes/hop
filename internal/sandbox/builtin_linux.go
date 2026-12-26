package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/greatliontech/sandbox"
	"golang.org/x/sys/unix"

	"github.com/TheAlphaOnes/hop/internal/store"
)

// The built-in sandbox is for Linux without bubblewrap. A library makes the
// walls. hop gives it a folder tree, a network with nothing in it, and a first
// process:
//
//	keeper ── hop wall (own network) ── hop inside --init ── command
//	          outside of the walls      inside, process 1
//
// The library can also do with less, Landlock without namespaces. hop does not
// take that: a command could then still talk to systemd and Docker over their
// Unix sockets, and start programs outside.

// wall is what hop wall needs to know. It comes through a pipe, because every
// user of the machine can see the arguments of a program.
type wall struct {
	Root       string // the folder tree that the command sees
	Dir        string
	Write      []string
	Read       []string
	Env        []string
	Command    []string
	AllNetwork bool
	Proxy      bool // there is a proxy at the socket "proxy", in this folder
}

// builtinReady says why the built-in sandbox can't work here.
var builtinReady = sync.OnceValue(func() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tier, lacks, err := sandbox.Reach(ctx, sandbox.Spec{Exec: insideHop, MinTier: sandbox.Strong})
	if err != nil {
		return err
	}
	if tier != sandbox.Strong {
		return errors.New(strings.Join(lacks, "; "))
	}
	return nil
})

func builtin(s Spec, env map[string]string) (*exec.Cmd, error) {
	own := filepath.Join(store.SessionPath(s.ID), "tmp") // the keeper removes it
	root, tmp := filepath.Join(own, "root"), filepath.Join(own, "files")
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{tmp, filepath.Join(root, filepath.Dir(insideHop)), filepath.Join(root, "etc")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	if err := linkOrCopy(exe, filepath.Join(root, insideHop)); err != nil {
		return nil, err
	}
	w := wall{Root: root, Dir: s.Dir, Write: []string{s.Folder, tmp}, Command: s.Command, AllNetwork: s.Network, Proxy: s.Proxy != nil}
	system := systemPaths
	if s.Network {
		system = append(slices.Clone(system), "/etc/resolv.conf")
	}
	for _, p := range system {
		if err := w.plant(p); err != nil {
			return nil, err
		}
	}
	w.Read = append(w.Read, s.Read...)
	if err := w.tidy(); err != nil {
		return nil, err
	}
	// Programs that don't look at TMPDIR use /tmp.
	if !slices.ContainsFunc(append(w.Read, w.Write...), func(p string) bool { return store.Inside("/tmp", p) }) {
		if err := os.Symlink(tmp, filepath.Join(root, "tmp")); err != nil {
			return nil, err
		}
	}
	// The user has the number 0 in there, and some programs treat it as root:
	// tar tries to give files away, and Claude Code refuses to start.
	for name, value := range map[string]string{"TMPDIR": tmp, "TAR_OPTIONS": "--no-same-owner", "IS_SANDBOX": "1"} {
		if _, ok := env[name]; !ok {
			env[name] = value
		}
	}
	for name, value := range env {
		w.Env = append(w.Env, name+"="+value)
	}
	plan, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	r, pipe, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	go func() { io.Copy(pipe, bytes.NewReader(plan)); pipe.Close() }()
	cmd := exec.Command(exe, "wall")
	cmd.ExtraFiles = []*os.File{r}
	cmd.Env = []string{"PATH=" + CleanPath}
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if !s.Network {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
			GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
			AmbientCaps: []uintptr{unix.CAP_NET_ADMIN}, // in its own network only
		}
	}
	return cmd, nil
}

// plant puts something of the system in the tree: a folder as a place to mount
// it, a link as a link, and a file as a copy.
func (w *wall) plant(p string) error {
	to := filepath.Join(w.Root, p)
	st, err := os.Stat(p)
	if err != nil {
		return nil // not each system has all of them
	}
	if !st.IsDir() {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		return os.WriteFile(to, b, 0o600)
	}
	if link, err := os.Readlink(p); err == nil {
		return os.Symlink(link, to)
	}
	w.Read = append(w.Read, p)
	return nil
}

// tidy makes the places for all folders, and drops those that are in another
// one: the library wants each only once.
func (w *wall) tidy() error {
	for _, write := range w.Write {
		for _, read := range w.Read {
			if read != write && store.Inside(read, write) {
				return fmt.Errorf("the sandbox may read %s, and the shared folder is in it; that needs bubblewrap", read)
			}
		}
	}
	slices.Sort(w.Read) // so a folder comes before what is in it
	var read []string
	for _, p := range w.Read {
		in := func(other string) bool { return store.Inside(other, p) }
		st, err := os.Stat(p)
		if err != nil || slices.ContainsFunc(w.Write, in) || slices.ContainsFunc(read, in) {
			continue
		}
		read = append(read, p)
		if !st.IsDir() {
			place := filepath.Join(w.Root, p)
			if err := errors.Join(os.MkdirAll(filepath.Dir(place), 0o700), os.WriteFile(place, nil, 0o600)); err != nil {
				return err
			}
		}
	}
	w.Read = read
	for _, p := range append(slices.Clone(read), w.Write...) {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			if err := os.MkdirAll(filepath.Join(w.Root, p), 0o700); err != nil {
				return err
			}
		}
	}
	return nil
}

func linkOrCopy(from, to string) error {
	if os.Link(from, to) == nil {
		return nil
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// RunWall is the process hop wall: it makes the sandbox, waits for its end, and
// passes on what the command says. It only returns when that failed.
func RunWall() error {
	runtime.LockOSThread() // the sandbox ends with the thread that started it
	plan := os.NewFile(3, "plan")
	var w wall
	if err := json.NewDecoder(plan).Decode(&w); err != nil {
		return err
	}
	plan.Close()
	if !w.AllNetwork {
		if err := loopbackUp(); err != nil {
			return err
		}
	}
	if w.Proxy {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		go forward(l, "proxy")
		w.Env, w.Command = putProxy(w.Env, l.Addr().String()), putProxy(w.Command, l.Addr().String())
	}
	spec := sandbox.Spec{Root: w.Root, Exec: insideHop, Args: append([]string{"inside", "--init", w.Dir}, w.Command...), Env: w.Env,
		// The network is that of this process: its own, or by the will of the owner all.
		Network: true, MinTier: sandbox.Strong, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	for _, p := range w.Read {
		spec.PathGrants = append(spec.PathGrants, sandbox.PathGrant{Path: p, Access: sandbox.ReadOnly})
	}
	for _, p := range w.Write {
		spec.PathGrants = append(spec.PathGrants, sandbox.PathGrant{Path: p, Access: sandbox.ReadWrite})
	}
	box, err := sandbox.New(spec)
	if err != nil {
		return err
	}
	if err := box.Start(context.Background()); err != nil {
		return err
	}
	end, err := box.Wait()
	if err != nil {
		return err
	}
	os.Exit(end.Code)
	return nil
}

func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	lo, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	lo.SetUint16(unix.IFF_UP | unix.IFF_RUNNING)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, lo); err != nil {
		return fmt.Errorf("the network of the sandbox: %w", err)
	}
	return nil
}

// runInit is process 1 in the built-in sandbox. The kernel keeps most signals
// from that one, and leaves it all orphans, so it can't be the command itself.
func runInit(dir string, args []string) error {
	// The library knows no folders in the shared one.
	if err := os.Chdir(dir); err != nil {
		return err
	}
	// A group of their own, as after bubblewrap: signals are for the command.
	if _, err := syscall.Setsid(); err != nil {
		return err
	}
	// Not signal.Ignore: the command would ignore them too.
	signal.Notify(make(chan os.Signal, 1))
	program, err := findProgram(args[0])
	if err != nil {
		return err
	}
	p, err := os.StartProcess(program, args, &os.ProcAttr{Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}})
	if err != nil {
		return err
	}
	for {
		var st syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &st, 0, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if pid != p.Pid {
			continue
		}
		if st.Signaled() {
			os.Exit(128 + int(st.Signal()))
		}
		os.Exit(st.ExitStatus())
	}
}
