package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func sandboxReady() error {
	switch runtime.GOOS {
	case "linux":
		if _, err := exec.LookPath("bwrap"); err != nil {
			return errors.New("the sandbox needs bubblewrap; install it with: sudo apt install bubblewrap")
		}
		if out, err := exec.Command("bwrap", "--unshare-all", "--ro-bind", "/", "/", "true").CombinedOutput(); err != nil {
			return fmt.Errorf("bubblewrap doesn't work on this machine: %s", strings.TrimSpace(string(out)))
		}
		return nil
	case "darwin":
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
			return errors.New("this Mac has no sandbox-exec")
		}
		return nil
	}
	return errors.New("there is no sandbox for " + runtime.GOOS + " yet")
}

const cleanPath = "/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// sandboxed runs command so that it can write only in ws, can't see the home
// folder, and has no network unless network is true.
func sandboxed(ctx context.Context, command, ws, dir string, network bool) (*exec.Cmd, error) {
	if err := sandboxReady(); err != nil {
		return nil, err
	}
	if runtime.GOOS == "linux" {
		return exec.CommandContext(ctx, "bwrap", bwrapArgs(command, ws, dir, network)...), nil
	}
	tmp := filepath.Join(ws, ".hop-tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", seatbelt(ws, network), "/bin/sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + cleanPath, "HOME=" + ws, "TMPDIR=" + tmp, "LANG=en_US.UTF-8", "TERM=dumb"}
	return cmd, nil
}

func bwrapArgs(command, ws, dir string, network bool) []string {
	a := []string{"--unshare-all", "--die-with-parent", "--new-session", "--clearenv",
		"--setenv", "PATH", cleanPath, "--setenv", "HOME", ws, "--setenv", "LANG", "C.UTF-8", "--setenv", "TERM", "dumb",
		"--ro-bind", "/usr", "/usr"}
	for _, p := range []string{"/bin", "/sbin", "/lib", "/lib32", "/lib64", "/opt",
		"/etc/alternatives", "/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/ld.so.conf.d", "/etc/localtime",
		"/etc/passwd", "/etc/group", "/etc/nsswitch.conf", "/etc/hosts", "/etc/ssl", "/etc/ca-certificates", "/etc/pki"} {
		a = append(a, "--ro-bind-try", p, p)
	}
	if network {
		a = append(a, "--share-net", "--ro-bind-try", "/etc/resolv.conf", "/etc/resolv.conf")
	}
	return append(a, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
		"--bind", ws, ws, "--chdir", dir, "/bin/sh", "-c", command)
}

func sbString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func seatbelt(ws string, network bool) string {
	var b strings.Builder
	b.WriteString(`(version 1)
(deny default)
(import "bsd.sb")
(allow process-fork process-exec)
(allow signal (target same-sandbox))
(allow process-info* (target same-sandbox))
(allow sysctl-read)
(allow file-read* (literal "/")
  (subpath "/usr") (subpath "/bin") (subpath "/sbin") (subpath "/System") (subpath "/opt")
  (subpath "/Library/Developer") (subpath "/Library/Apple") (subpath "/private/etc")
  (subpath "/private/var/select") (subpath "/private/var/db/timezone") (subpath "/private/var/db/xcode_select_link")
  (subpath "/dev"))
(allow file-read-metadata (literal "/etc") (literal "/var") (literal "/tmp") (literal "/private") (literal "/private/var") (literal "/Library"))
(allow file-write* (literal "/dev/null") (literal "/dev/zero") (literal "/dev/stdout") (literal "/dev/stderr") (literal "/dev/dtracehelper"))
`)
	for p := filepath.Dir(ws); p != "/"; p = filepath.Dir(p) {
		fmt.Fprintf(&b, "(allow file-read-metadata (literal %s))\n", sbString(p))
	}
	fmt.Fprintf(&b, "(allow file-read* file-write* (subpath %s))\n", sbString(ws))
	if network {
		b.WriteString(`(allow network-outbound (remote ip))
(allow network-outbound (literal "/private/var/run/mDNSResponder"))
(allow system-socket)
(allow mach-lookup (global-name "com.apple.SystemConfiguration.configd") (global-name "com.apple.trustd.agent") (global-name "com.apple.dnssd.service"))
`)
	} else {
		b.WriteString("(deny network*)\n")
	}
	return b.String()
}
