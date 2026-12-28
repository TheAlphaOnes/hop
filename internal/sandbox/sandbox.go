//go:build linux || darwin

// Package sandbox holds a command: the walls around it, and the one way out.
package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

const CleanPath = "/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// Spec is what the gate tells a keeper through a pipe. It is never on disk,
// because the environment can hold secrets.
type Spec struct {
	ID        string
	Peer      string
	Who       string // for the log
	Command   []string
	Folder    string
	Dir       string
	Env       map[string]string
	Host      bool
	Full      bool // on the host, and not because somebody approved this command
	Input     bool
	Network   bool
	Read      []string
	Keep      time.Duration
	Timeout   time.Duration
	MaxOutput int64

	MaxMemory    int64 // bytes
	Swap         bool  // what does not fit in MaxMemory may go there
	MaxProcesses int
	Depth        int // the machines that its work came through, with this one

	Hosts  []string // what it can reach without Network
	Logins []string

	Aside bool // forget it once a client saw its end

	Terminal *proto.Terminal
	TTY      string // the device of the terminal, which the keeper made

	Machine     string        // its name, for a notice
	Notify      string        // where to tell that it is over; empty for nowhere
	NotifyAfter time.Duration // only if it ran for longer

	Proxy *proxy `json:"-"` // only in the keeper
}

var variableRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func CheckEnv(env map[string]string) error {
	size := 0
	for name, value := range env {
		if !variableRe.MatchString(name) || strings.ContainsRune(value, 0) {
			return proto.NewProblem(proto.BadRequest, "bad variable %q", name)
		}
		// On a Mac these would reach sandbox-exec itself, before the sandbox is there.
		if strings.HasPrefix(name, "DYLD_") || strings.HasPrefix(name, "LD_") || name == procs.Variable {
			return proto.NewProblem(proto.Forbidden, "the variable %s can't be set", name)
		}
		size += len(name) + len(value)
	}
	if size > 256<<10 {
		return proto.NewProblem(proto.BadRequest, "the environment is too large")
	}
	return nil
}

func Build(s Spec) (*exec.Cmd, error) {
	if s.Host {
		return onHost(s), nil
	}
	env := map[string]string{"PATH": sandboxPath(s.Read), "HOME": s.Folder, "LANG": "C.UTF-8", "TERM": "dumb"}
	if s.Terminal != nil {
		env["TERM"] = s.Terminal.Name
	}
	if runtime.GOOS == "darwin" {
		env["LANG"] = "en_US.UTF-8"
	}
	for name, value := range s.Env {
		env[name] = value
	}
	env[procs.Variable] = s.ID
	if s.Proxy != nil {
		for name, value := range s.Proxy.env() {
			env[name] = value
		}
	}
	if runtime.GOOS == "linux" {
		if bubblewrapReady() != nil {
			return builtin(s, env)
		}
		return bubblewrap(s, env)
	}
	tmp := filepath.Join(store.SessionPath(s.ID), "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, err
	}
	// Claude Code uses /tmp whatever TMPDIR says, unless it is told.
	for _, name := range []string{"TMPDIR", "CLAUDE_CODE_TMPDIR"} {
		if _, ok := s.Env[name]; !ok {
			env[name] = tmp
		}
	}
	if _, ok := s.Env["PATH"]; !ok {
		// Apple's git and others in /usr/bin only look for the real ones, and
		// keep notes in a place that a sandbox must not write to.
		if tools, err := os.Readlink("/var/db/xcode_select_link"); err == nil {
			env["PATH"] = tools + "/usr/bin:" + tools + "/Toolchains/XcodeDefault.xctoolchain/usr/bin:" + env["PATH"]
		}
	}
	args := []string{"-p", seatbelt(s, tmp), "--"}
	for _, a := range s.Command {
		if s.Proxy != nil {
			a = strings.ReplaceAll(a, ProxyLater, s.Proxy.addr)
		}
		args = append(args, a)
	}
	cmd := exec.Command("/usr/bin/sandbox-exec", args...)
	cmd.Dir = s.Dir
	for name, value := range env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	return cmd, nil
}

// sandboxPath adds the folders with programs that the owner allowed.
func sandboxPath(read []string) string {
	p := SystemPath()
	for _, r := range read {
		if st, err := os.Stat(filepath.Join(r, "bin")); err == nil && st.IsDir() {
			p += ":" + filepath.Join(r, "bin")
		}
		p += ":" + r
	}
	return p
}
