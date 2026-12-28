//go:build linux || darwin

package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// termux is where the Android app Termux has its programs. The path is a part
// of them, so it is the same on each phone.
const termux = "/data/data/com.termux/files/usr"

// SystemPath has the folders with the programs of the system. On Android, those of
// Termux come first, because the ones of the system can do less.
func SystemPath() string {
	if runtime.GOOS == "android" {
		return termux + "/bin:/system/bin"
	}
	return CleanPath
}

// fullPath has also the programs that only the owner's own terminal finds, and
// hop itself, which a login through SSH often has no path to.
func fullPath(read []string) string {
	var all []string
	where := sandboxPath(read) + ":" + os.Getenv("PATH")
	if exe, err := os.Executable(); err == nil {
		where += ":" + filepath.Dir(exe)
	}
	for _, dir := range filepath.SplitList(where) {
		if dir != "" && !slices.Contains(all, dir) {
			all = append(all, dir)
		}
	}
	return strings.Join(all, ":")
}

// HasProgram says whether a command could start this program, by its name.
func HasProgram(name string, read []string, full bool) bool {
	where := sandboxPath(read)
	if full {
		where = fullPath(read)
	}
	return programIn(name, where) != ""
}

func programIn(name, where string) string {
	for _, dir := range filepath.SplitList(where) {
		if found, err := exec.LookPath(filepath.Join(dir, name)); err == nil && filepath.IsAbs(found) {
			return found
		}
	}
	return ""
}

// onHost starts a command outside of the sandbox: one that the owner approved, or
// any of a computer with full rights.
func onHost(s Spec) *exec.Cmd {
	env := map[string]string{"PATH": SystemPath(), "LANG": "C.UTF-8"}
	switch runtime.GOOS {
	case "darwin":
		env["LANG"] = "en_US.UTF-8"
	case "android":
		env["PREFIX"], env["TMPDIR"] = termux, termux+"/tmp"
		// Android has no /usr/bin/env, with which many scripts begin. This
		// library of Termux makes them start.
		if lib := firstFile(termux+"/lib/libtermux-exec-ld-preload.so", termux+"/lib/libtermux-exec.so"); lib != "" {
			env["LD_PRELOAD"] = lib
		}
	}
	// Not all of this environment: a client could add to it through SSH.
	for _, name := range []string{"HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "XDG_RUNTIME_DIR"} {
		if v, ok := os.LookupEnv(name); ok {
			env[name] = v
		}
	}
	if s.Terminal != nil {
		env["TERM"] = s.Terminal.Name
	}
	command := s.Command
	if s.Full {
		// The programs of the owner too, where nobody checks each command.
		env["PATH"] = fullPath(s.Read)
		if os.Getuid() == 0 && InContainer() {
			env["IS_SANDBOX"] = "1" // or Claude Code refuses to work as root
		}
		if s.Proxy != nil {
			for name, value := range s.Proxy.env() {
				env[name] = value
			}
			command = putProxy(command, s.Proxy.addr)
		}
		for name, value := range s.Env {
			env[name] = value
		}
		// The hop that it may start uses the machines of this one.
		env["HOP_HOME"], env["HOP_BIN"], env[proto.DepthVariable] = store.Home, store.Program(), strconv.Itoa(s.Depth)
	}
	env[procs.Variable] = s.ID
	program := command[0]
	if runtime.GOOS == "android" && program == "/bin/sh" { // that one can't do much
		program = firstFile(termux+"/bin/sh", program)
	}
	if !strings.Contains(program, "/") {
		if found := programIn(program, env["PATH"]); found != "" {
			program = found
		}
	}
	cmd := exec.Command(program, command[1:]...)
	cmd.Args[0] = command[0]
	cmd.Dir = s.Dir
	for name, value := range env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	return cmd
}

// InContainer knows Docker, Podman and Kubernetes.
func InContainer() bool {
	return firstFile("/.dockerenv", "/run/.containerenv", "/var/run/secrets/kubernetes.io") != ""
}

// firstFile gives the first of the paths that is there, or nothing.
func firstFile(paths ...string) string {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}
