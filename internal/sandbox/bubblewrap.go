//go:build linux || darwin

package sandbox

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/TheAlphaOnes/hop/internal/store"
)

// canLockUserns says whether bubblewrap can stop a command from making user
// namespaces of its own, which is a common way to reach bugs in the kernel.
var canLockUserns = sync.OnceValue(func() bool {
	return exec.Command("bwrap", "--unshare-all", "--unshare-user", "--disable-userns", "--ro-bind", "/", "/", "true").Run() == nil
})

// bubblewrap gives its options through a pipe, because every user of the
// machine can see the arguments of a program, and variables can hold secrets.
func bubblewrap(s Spec, env map[string]string) (*exec.Cmd, error) {
	options := bwrapOptions(s, env, canLockUserns())
	command := s.Command
	if s.Proxy != nil || s.Terminal != nil {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		door := []string{"--ro-bind", exe, insideHop}
		if s.Proxy != nil {
			door = append(door, "--ro-bind", filepath.Join(store.SessionPath(s.ID), "proxy"), insideDoor)
			command = append([]string{insideHop, "inside"}, command...)
		}
		if s.Terminal != nil {
			command = append([]string{insideHop, "inside", "--tty"}, command...)
		}
		options = append(door, options...)
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	opts := strings.Join(options, "\x00") + "\x00"
	go func() { io.WriteString(w, opts); w.Close() }()
	cmd := exec.Command("bwrap", append([]string{"--args", "3", "--"}, command...)...)
	cmd.ExtraFiles = []*os.File{r}
	cmd.Env = []string{"PATH=" + CleanPath}
	return cmd, nil
}

// systemPaths is what a Linux sandbox sees of the system, if it is there.
var systemPaths = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/opt",
	"/etc/alternatives", "/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/ld.so.conf.d", "/etc/localtime",
	"/etc/passwd", "/etc/group", "/etc/nsswitch.conf", "/etc/hosts", "/etc/ssl", "/etc/ca-certificates", "/etc/pki", "/etc/crypto-policies"}

func bwrapOptions(s Spec, env map[string]string, lockUserns bool) []string {
	a := []string{"--unshare-all", "--die-with-parent", "--clearenv", "--hostname", "sandbox"}
	// A new session would take the terminal away from the command. See
	// docs/security.md for why it can keep it.
	if s.Terminal == nil {
		a = append(a, "--new-session")
	}
	if lockUserns {
		a = append(a, "--unshare-user", "--disable-userns")
	}
	for name, value := range env {
		a = append(a, "--setenv", name, value)
	}
	for _, p := range systemPaths {
		a = append(a, "--ro-bind-try", p, p)
	}
	if s.Network {
		a = append(a, "--share-net", "--ro-bind-try", "/etc/resolv.conf", "/etc/resolv.conf")
	}
	a = append(a, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp")
	for _, p := range s.Read {
		a = append(a, "--ro-bind-try", p, p)
	}
	// The rest is an empty place of its own. Read-only, so that a file that
	// would be gone afterwards is an error at once.
	return append(a, "--bind", s.Folder, s.Folder, "--remount-ro", "/", "--chdir", s.Dir)
}
