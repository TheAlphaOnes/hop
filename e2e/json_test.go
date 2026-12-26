package e2e

import (
	"encoding/json"
	"testing"
)

// What agents read must stay JSON, also when there is nothing.
func TestJSON(t *testing.T) {
	r := fullRig(t)
	read := func(home string, to any, args ...string) {
		t.Helper()
		out := r.ok(home, append(args, "--json")...)
		if err := json.Unmarshal([]byte(out), to); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	var none []any
	read(t.TempDir(), &none, "list")
	read(t.TempDir(), &none, "jobs")
	if none == nil || len(none) > 0 {
		t.Fatal(none)
	}
	r.hop(r.agent, "run", "box", "exit 5")
	var machines []struct{ Name string }
	var info struct{ Mode, Folder string }
	var jobs []struct {
		Machine, State string
		End            struct{ Code int }
	}
	read(r.agent, &machines, "ls")
	read(r.agent, &info, "info", "box")
	read(r.agent, &jobs, "jobs")
	if len(machines) != 1 || machines[0].Name != "box" || info.Mode != "full" || info.Folder != r.ws ||
		len(jobs) != 1 || jobs[0].Machine != "box" || jobs[0].State != "ended" || jobs[0].End.Code != 5 {
		t.Fatal(machines, info, jobs)
	}
}
