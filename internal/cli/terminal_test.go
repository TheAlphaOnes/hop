package cli

import "testing"

func TestEscape(t *testing.T) {
	for _, c := range []struct {
		typed, sent string
		leave       bool
	}{
		{"ls\r", "ls\r", false},
		{"~.", "", true},
		{"ls\r~.more", "ls\r", true},
		{"a~.", "a~.", false},
		{"\r~~.", "\r~.", false},
		{"\r~~~.", "\r~~.", false}, // only the start of a line counts
		{"\r~a\r~.", "\r~a\r", true},
		{"\r~\r~.", "\r~\r", true},
		{"\n~.", "\n", true},
		{"cd ~\r", "cd ~\r", false},
	} {
		// The pieces can be split anywhere.
		for cut := range len(c.typed) + 1 {
			e := newEscape()
			sent, leave := e.take([]byte(c.typed[:cut]))
			if !leave {
				more, l := e.take([]byte(c.typed[cut:]))
				sent, leave = append(sent, more...), l
			}
			if string(sent) != c.sent || leave != c.leave {
				t.Errorf("%q cut at %d: %q %t", c.typed, cut, sent, leave)
			}
		}
	}
}
