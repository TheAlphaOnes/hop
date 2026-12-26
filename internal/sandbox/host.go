package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/procs"
)

// termux is where the Android app Termux has its programs. The path is a part
// of them, so it is the same on each phone.
const termux = "/data/data/com.termux/files/usr"

// onHost starts a command outside of the sandbox: one that the owner approved, or
// any of a computer with full rights.
func onHost(s Spec) *exec.Cmd {
	env := map[string]string{"PATH": CleanPath, "LANG": "C.UTF-8"}
	switch runtime.GOOS {
	case "darwin":
		env["LANG"] = "en_US.UTF-8"
	case "android":
		env["PATH"], env["PREFIX"], env["TMPDIR"] = termux+"/bin:/system/bin", termux, termux+"/tmp"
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
	command := s.Command
	if s.Full {
		// The programs of the owner too, where nobody checks each command.
		env["PATH"] = sandboxPath(s.Read) + ":" + env["PATH"] + ":" + os.Getenv("PATH")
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
	}
	env[procs.Variable] = s.ID
	program := command[0]
	if runtime.GOOS == "android" && program == "/bin/sh" { // that one can't do much
		program = firstFile(termux+"/bin/sh", program)
	}
	if !strings.Contains(program, "/") {
		for _, dir := range filepath.SplitList(env["PATH"]) {
			if found, err := exec.LookPath(filepath.Join(dir, program)); err == nil && filepath.IsAbs(found) {
				program = found
				break
			}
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
