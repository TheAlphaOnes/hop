//go:build linux || darwin

package sandbox

import "testing"

func TestShellOf(t *testing.T) {
	const passwd = "root:x:0:0:root:/root:/bin/bash\n# a comment\nann:x:1000:1000:Ann, the second:/home/ann:/usr/bin/fish\nshort:x:1001\n"
	for uid, want := range map[int]string{0: "/bin/bash", 1000: "/usr/bin/fish", 1001: "", 5: ""} {
		if got := shellOf(passwd, uid); got != want {
			t.Errorf("%d: %q", uid, got)
		}
	}
}
