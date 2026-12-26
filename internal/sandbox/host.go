package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/TheAlphaOnes/hop/internal/procs"
)

// termux is where the Android app Termux has its programs. The path is a part
// of them, so it is the same on each phone.
const termux = "/data/data/com.termux/files/usr"

// onHost starts a command that the owner approved, outside of the sandbox.
func onHost(s Spec) *exec.Cmd {
	program := s.Command[0]
	if runtime.GOOS == "android" && program == "/bin/sh" { // that one can't do much
		program = firstFile(termux+"/bin/sh", program)
	}
	cmd := exec.Command(program, s.Command[1:]...)
	cmd.Dir = s.Dir
	// Not all of this environment: a client could add to it through SSH.
	cmd.Env = []string{"PATH=" + CleanPath, procs.Variable + "=" + s.ID, "LANG=C.UTF-8"}
	switch runtime.GOOS {
	case "darwin":
		cmd.Env[2] = "LANG=en_US.UTF-8"
	case "android":
		cmd.Env[0] = "PATH=" + termux + "/bin:/system/bin"
		cmd.Env = append(cmd.Env, "PREFIX="+termux, "TMPDIR="+termux+"/tmp")
		// Android has no /usr/bin/env, with which many scripts begin. This
		// library of Termux makes them start.
		if lib := firstFile(termux+"/lib/libtermux-exec-ld-preload.so", termux+"/lib/libtermux-exec.so"); lib != "" {
			cmd.Env = append(cmd.Env, "LD_PRELOAD="+lib)
		}
	}
	for _, name := range []string{"HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "XDG_RUNTIME_DIR"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	return cmd
}

// firstFile gives the first of the paths that is there, or nothing.
func firstFile(paths ...string) string {
	for _, p := range paths {
		if _, err := os.Stat(filepath.Clean(p)); err == nil {
			return p
		}
	}
	return ""
}
