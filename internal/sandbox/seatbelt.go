//go:build linux || darwin

package sandbox

import (
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/store"
)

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
	if s.TTY != "" {
		// The terminal of this session and no other: /dev/tty means the own one.
		// To tell its name, a program looks through the list in /dev.
		fmt.Fprintf(&b, "(allow file-read* file-write* file-ioctl (literal %s) (literal \"/dev/tty\"))\n(allow file-read-data (literal \"/dev\"))\n", sbString(s.TTY))
	}
	seen := map[string]bool{}
	for _, dir := range append([]string{s.Folder, tmp}, s.Read...) {
		for p := filepath.Dir(dir); p != "/" && !seen[p]; p = filepath.Dir(p) {
			seen[p] = true
			fmt.Fprintf(&b, "(allow file-read-metadata (literal %s))\n", sbString(p))
		}
	}
	// Xcode can have another name, such as Xcode-beta. Only root can choose it.
	if tools, err := store.RealPath("/var/db/xcode_select_link"); err == nil {
		if app, found := strings.CutSuffix(tools, ".app/Contents/Developer"); found && filepath.Dir(app) == "/Applications" {
			fmt.Fprintf(&b, "(allow file-read* (subpath %s))\n", sbString(app+".app"))
		}
	}
	for _, dir := range s.Read {
		fmt.Fprintf(&b, "(allow file-read* (subpath %s))\n", sbString(dir))
	}
	fmt.Fprintf(&b, "(allow file-read* file-write* (subpath %s) (subpath %s))\n", sbString(s.Folder), sbString(tmp))
	if s.Proxy != nil {
		_, port, _ := net.SplitHostPort(s.Proxy.addr)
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
