package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	cleanPath       = "/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	sessionVariable = "HOP_SESSION"
)

// sandboxReady says why this machine has no sandbox.
func sandboxReady() error {
	switch runtime.GOOS {
	case "linux":
		path, err := exec.LookPath("bwrap")
		if err != nil {
			return errors.New("the sandbox needs bubblewrap; install it with your package manager, such as: sudo apt install bubblewrap")
		}
		if st, err := os.Stat(path); err != nil || st.Mode()&os.ModeSetuid != 0 {
			return fmt.Errorf("%s runs as root (setuid), which had security holes; install the normal bubblewrap", path)
		}
		out, err := exec.Command("bwrap", "--unshare-all", "--ro-bind", "/", "/", "true").CombinedOutput()
		if err == nil {
			return nil
		}
		if b, _ := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"); strings.TrimSpace(string(b)) == "1" {
			return errors.New(`Ubuntu blocks bubblewrap until it has an AppArmor profile. Run:
  sudo apt install apparmor-profiles
  sudo cp /usr/share/apparmor/extra-profiles/bwrap-userns-restrict /etc/apparmor.d/
  sudo apparmor_parser -r /etc/apparmor.d/bwrap-userns-restrict`)
		}
		return fmt.Errorf("bubblewrap doesn't work on this machine: %s", strings.TrimSpace(string(out)))
	case "darwin":
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
			return errors.New("this Mac has no sandbox-exec")
		}
		return nil
	}
	return errors.New("there is no sandbox for " + runtime.GOOS + " yet")
}

// proveSandbox tries to break out. Apple doesn't promise that sandbox-exec goes
// on working, and a sandbox that silently does nothing is worse than none. The
// answer is kept until the system or hop changes.
func proveSandbox() error {
	if err := sandboxReady(); err != nil {
		return err
	}
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return err
	}
	key := version + " " + unix.ByteSliceToString(u.Release[:]) + " " + unix.ByteSliceToString(u.Version[:])
	proof := filepath.Join(hopHome, "sandbox-proof")
	if b, err := os.ReadFile(proof); err == nil && string(b) == key {
		return nil
	}
	dir, err := os.MkdirTemp(hopHome, "proof-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	in, secret, planted := filepath.Join(dir, "in"), filepath.Join(dir, "secret"), filepath.Join(dir, "planted")
	if err := errors.Join(os.Mkdir(in, 0o700), os.WriteFile(secret, []byte("SECRET"), 0o600)); err != nil {
		return err
	}
	id := longID()
	defer os.RemoveAll(sessionPath(id))
	cmd, err := buildCommand(Spec{ID: id, Folder: in, Dir: in, Command: []string{"/bin/sh", "-c",
		`echo works > "$1"; cat "$1"; cat "$2"; ls "$4"; echo x > "$3"`, "sh", filepath.Join(in, "file"), secret, planted, dir}})
	if err != nil {
		return err
	}
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), "works") {
		return fmt.Errorf("the sandbox doesn't work on this machine: %s", printable(strings.TrimSpace(string(out))))
	}
	if _, err := os.Stat(planted); err == nil || strings.Contains(string(out), "SECRET") {
		return errors.New("the sandbox does not hold on this machine, so hop won't use it")
	}
	return writeAtomic(proof, []byte(key), 0o600)
}

// canLockUserns says whether bubblewrap can stop a command from making user
// namespaces of its own, which is a common way to reach bugs in the kernel.
var canLockUserns = sync.OnceValue(func() bool {
	return exec.Command("bwrap", "--unshare-all", "--unshare-user", "--disable-userns", "--ro-bind", "/", "/", "true").Run() == nil
})

var variableRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func checkEnv(env map[string]string) error {
	size := 0
	for name, value := range env {
		if !variableRe.MatchString(name) || strings.ContainsRune(value, 0) {
			return problem(badRequest, "bad variable %q", name)
		}
		// On a Mac these would reach sandbox-exec itself, before the sandbox is there.
		if strings.HasPrefix(name, "DYLD_") || strings.HasPrefix(name, "LD_") || name == sessionVariable {
			return problem(forbidden, "the variable %s can't be set", name)
		}
		size += len(name) + len(value)
	}
	if size > 256<<10 {
		return problem(badRequest, "the environment is too large")
	}
	return nil
}

func buildCommand(s Spec) (*exec.Cmd, error) {
	if s.Host {
		cmd := exec.Command(s.Command[0], s.Command[1:]...)
		cmd.Dir = s.Dir
		// Not all of this environment: a client could add to it through SSH.
		cmd.Env = []string{"PATH=" + cleanPath, sessionVariable + "=" + s.ID, "LANG=C.UTF-8"}
		if runtime.GOOS == "darwin" {
			cmd.Env[2] = "LANG=en_US.UTF-8"
		}
		for _, name := range []string{"HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "XDG_RUNTIME_DIR"} {
			if v, ok := os.LookupEnv(name); ok {
				cmd.Env = append(cmd.Env, name+"="+v)
			}
		}
		return cmd, nil
	}
	env := map[string]string{"PATH": sandboxPath(s.Read), "HOME": s.Folder, "LANG": "C.UTF-8", "TERM": "dumb"}
	if runtime.GOOS == "darwin" {
		env["LANG"] = "en_US.UTF-8"
	}
	for name, value := range s.Env {
		env[name] = value
	}
	env[sessionVariable] = s.ID
	if s.proxy != nil {
		for name, value := range s.proxy.env() {
			env[name] = value
		}
	}
	if runtime.GOOS == "linux" {
		return bubblewrap(s, env)
	}
	tmp := filepath.Join(sessionPath(s.ID), "tmp")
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
		if s.proxy != nil {
			a = strings.ReplaceAll(a, proxyLater, s.proxy.addr)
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
	p := cleanPath
	for _, r := range read {
		if st, err := os.Stat(filepath.Join(r, "bin")); err == nil && st.IsDir() {
			p += ":" + filepath.Join(r, "bin")
		}
		p += ":" + r
	}
	return p
}

// bubblewrap gives its options through a pipe, because every user of the
// machine can see the arguments of a program, and variables can hold secrets.
func bubblewrap(s Spec, env map[string]string) (*exec.Cmd, error) {
	options := bwrapOptions(s, env, canLockUserns())
	command := s.Command
	if s.proxy != nil {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		door := []string{"--ro-bind", exe, insideHop, "--ro-bind", filepath.Join(sessionPath(s.ID), "proxy"), insideDoor}
		options = append(door, options...)
		command = append([]string{insideHop, "inside"}, command...)
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	opts := strings.Join(options, "\x00") + "\x00"
	go func() { io.WriteString(w, opts); w.Close() }()
	cmd := exec.Command("bwrap", append([]string{"--args", "3", "--"}, command...)...)
	cmd.ExtraFiles = []*os.File{r}
	cmd.Env = []string{"PATH=" + cleanPath}
	return cmd, nil
}

func bwrapOptions(s Spec, env map[string]string, lockUserns bool) []string {
	a := []string{"--unshare-all", "--die-with-parent", "--new-session", "--clearenv", "--hostname", "sandbox"}
	if lockUserns {
		a = append(a, "--unshare-user", "--disable-userns")
	}
	for name, value := range env {
		a = append(a, "--setenv", name, value)
	}
	a = append(a, "--ro-bind", "/usr", "/usr")
	for _, p := range []string{"/bin", "/sbin", "/lib", "/lib32", "/lib64", "/opt",
		"/etc/alternatives", "/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/ld.so.conf.d", "/etc/localtime",
		"/etc/passwd", "/etc/group", "/etc/nsswitch.conf", "/etc/hosts", "/etc/ssl", "/etc/ca-certificates", "/etc/pki", "/etc/crypto-policies"} {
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

func sbString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// seatbelt starts from nothing. The profiles of the system that others import
// (bsd.sb) also let a command see the names of all files, and many services.
func seatbelt(s Spec, tmp string) string {
	var b strings.Builder
	b.WriteString(`(version 1)
(deny default)
(allow process-fork process-exec)
(allow signal (target same-sandbox))
(allow process-info* (target same-sandbox))
(allow process-codesigning-status* (target same-sandbox))
(allow sysctl-read)
(allow system-fcntl)
(allow user-preference-read)
(allow ipc-posix-sem)
(allow ipc-posix-shm-read* (ipc-posix-name "apple.shm.notification_center"))
(allow mach-lookup
  (global-name "com.apple.system.opendirectoryd.libinfo")
  (global-name "com.apple.system.opendirectoryd.membership")
  (global-name "com.apple.system.logger")
  (global-name "com.apple.system.notification_center")
  (global-name "com.apple.logd"))
(allow file-read* (literal "/")
  (subpath "/usr") (subpath "/bin") (subpath "/sbin") (subpath "/System") (subpath "/opt")
  (subpath "/Library/Developer") (subpath "/Library/Apple") (subpath "/Library/Preferences/Logging")
  (literal "/Library/Preferences/.GlobalPreferences.plist") (subpath "/private/etc")
  (subpath "/private/var/select") (subpath "/private/var/db/timezone") (subpath "/private/var/db/xcode_select_link")
  (subpath "/private/var/db/dyld") (subpath "/Applications/Xcode.app"))
(deny file-read* (subpath "/opt/homebrew/var") (subpath "/usr/local/var")
  (subpath "/private/etc/ssh") (subpath "/private/etc/cups"))
(allow file-read-metadata (literal "/etc") (literal "/var") (literal "/tmp") (literal "/private") (literal "/private/var")
  (literal "/Library") (literal "/Library/Preferences") (literal "/Applications") (literal "/dev") (literal "/private/var/db"))
(allow file-read* file-write-data file-ioctl
  (literal "/dev/null") (literal "/dev/zero") (literal "/dev/dtracehelper"))
(allow file-read* (literal "/dev/random") (literal "/dev/urandom") (literal "/dev/autofs_nowait"))
(allow file-read* file-write-data (literal "/dev/stdin") (literal "/dev/stdout") (literal "/dev/stderr") (subpath "/dev/fd"))
`)
	seen := map[string]bool{}
	for _, dir := range append([]string{s.Folder, tmp}, s.Read...) {
		for p := filepath.Dir(dir); p != "/" && !seen[p]; p = filepath.Dir(p) {
			seen[p] = true
			fmt.Fprintf(&b, "(allow file-read-metadata (literal %s))\n", sbString(p))
		}
	}
	// Xcode can have another name, such as Xcode-beta. Only root can choose it.
	if tools, err := realPath("/var/db/xcode_select_link"); err == nil {
		if app, found := strings.CutSuffix(tools, ".app/Contents/Developer"); found && filepath.Dir(app) == "/Applications" {
			fmt.Fprintf(&b, "(allow file-read* (subpath %s))\n", sbString(app+".app"))
		}
	}
	for _, dir := range s.Read {
		fmt.Fprintf(&b, "(allow file-read* (subpath %s))\n", sbString(dir))
	}
	fmt.Fprintf(&b, "(allow file-read* file-write* (subpath %s) (subpath %s))\n", sbString(s.Folder), sbString(tmp))
	if s.proxy != nil {
		_, port, _ := net.SplitHostPort(s.proxy.addr)
		fmt.Fprintf(&b, "(allow network-outbound (remote ip \"localhost:%s\"))\n(allow system-socket)\n", port)
	}
	if s.Network {
		b.WriteString(`(allow network-outbound (remote ip))
(allow network-bind network-inbound (local ip "localhost:*"))
(allow network-outbound (literal "/private/var/run/mDNSResponder"))
(allow file-read-metadata (literal "/private/var/run") (literal "/private/var/run/resolv.conf"))
(allow file-read* (literal "/private/var/run/resolv.conf"))
(allow system-socket)
(allow mach-lookup (global-name "com.apple.SystemConfiguration.configd") (global-name "com.apple.SystemConfiguration.DNSConfiguration")
  (global-name "com.apple.trustd") (global-name "com.apple.trustd.agent") (global-name "com.apple.dnssd.service"))
`)
	}
	return b.String()
}
