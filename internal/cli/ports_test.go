package cli

import (
	"strings"
	"testing"
)

// A script that reads the ports must find none, and not a sentence.
func TestNoPortsOnStdout(t *testing.T) {
	var out, notes strings.Builder
	showPorts(&out, &notes, "box", nil)
	if out.String() != "" || !strings.Contains(notes.String(), "Nothing listens on box") {
		t.Fatalf("%q %q", out.String(), notes.String())
	}
}
