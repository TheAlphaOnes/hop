//go:build linux || darwin

package sandbox

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// LoginShell starts the shell that a login of this user gets. It comes from the
// system, and not from a variable, which a client of SSH could set.
func LoginShell() []string {
	shell := ""
	switch runtime.GOOS {
	case "darwin": // its users are not in /etc/passwd
		if u, err := user.Current(); err == nil {
			out, _ := exec.Command("/usr/bin/dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output()
			_, shell, _ = strings.Cut(strings.TrimSpace(string(out)), " ")
		}
	case "android":
		shell = firstFile(termux+"/bin/bash", termux+"/bin/sh")
	default:
		b, _ := os.ReadFile("/etc/passwd")
		shell = shellOf(string(b), os.Getuid())
	}
	// Who has full rights can start any program, so these keep nobody out.
	if name := filepath.Base(shell); name == "nologin" || name == "false" || firstFile(shell) == "" {
		shell = "/bin/sh"
	}
	return []string{shell, "-l"}
}

// shellOf reads the shell of a user from the lines of /etc/passwd.
func shellOf(passwd string, uid int) string {
	for line := range strings.Lines(passwd) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), ":")
		if len(f) == 7 && f[2] == strconv.Itoa(uid) {
			return f[6]
		}
	}
	return ""
}

// Shell starts a shell in the sandbox, which has the programs of the system only.
func Shell() []string {
	if bash := firstFile("/bin/bash", "/usr/bin/bash"); bash != "" {
		return []string{bash}
	}
	return []string{"/bin/sh"}
}
