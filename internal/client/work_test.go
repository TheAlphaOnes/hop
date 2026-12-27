package client

import "testing"

// A machine may answer with anything. git gets none of these.
func TestNamesFromAMachine(t *testing.T) {
	for _, bad := range []string{"", "main", "hop/", "hop/0123456789ab ", "hop/0123456789ab\n", "hop/../main", "--upload-pack=x",
		"hop/0123456789a", "hop/0123456789abc", "hop/0123456789AB", "refs/heads/hop/0123456789ab", "hop/0123456789ab:main", "+hop/0123456789ab"} {
		if goodBranch(bad) {
			t.Errorf("branch %q", bad)
		}
	}
	for _, bad := range []string{"", ".", "..", "/etc", "a/../..", "../a", "a//b", "a/", "-x", "--upload-pack=x", "a\nb", "a\tb", "a\x1b[2J", "a\x00b"} {
		if goodFolder(bad) {
			t.Errorf("folder %q", bad)
		}
	}
	if !goodBranch("hop/0123456789ab") || !goodFolder("here/my-app-0123abcd.hop-0123456789ab") || !goodFolder("my app") {
		t.Error("good names are refused")
	}
}
