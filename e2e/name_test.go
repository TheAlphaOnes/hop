//go:build linux || darwin

package e2e

import (
	"strings"
	"testing"
)

func TestRename(t *testing.T) {
	r := fullRig(t)
	r.ok(r.agent, "rename", "box", "Phone")
	r.ok(r.agent, "rename", "Phone", "phone") // the same file on a Mac
	if out := r.ok(r.agent, "run", "phone", "echo hi"); out != "hi\n" {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "list"); !strings.HasPrefix(out, "phone ") || strings.Contains(out, "box") {
		t.Fatal(out)
	}
	r.fails("no machine", r.agent, "run", "box", "echo hi")
	r.fails("no machine", r.agent, "rename", "box", "other")
	for _, bad := range []string{"all", "my phone", "../x", ""} {
		r.fails("can't be the name", r.agent, "rename", "phone", bad)
	}
	r.ok(r.agent, "add", r.share()) // its old name is free again
	r.fails("already have", r.agent, "rename", "box", "PHONE")
	r.ok(r.agent, "run", "box", "echo hi")
	r.ok(r.agent, "remove", "phone")
}
