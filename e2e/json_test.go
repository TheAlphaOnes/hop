//go:build linux || darwin

package e2e

import (
	"encoding/json"
	"regexp"
	"strings"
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

func TestOwnerJSON(t *testing.T) {
	r := newRigVia(t, true)
	var code struct {
		Code, Address, Via, Mode string
		Port                     int
	}
	read := func(to any, args ...string) {
		t.Helper()
		out := r.ok(r.target, append(args, "--json")...)
		if err := json.Unmarshal([]byte(out), to); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	read(&code, "share", "--direct", "--address", "127.0.0.1", "--name", "box", "--dir", r.ws, "--mode", "full")
	if code.Via != "direct" || code.Mode != "full" || code.Address != "127.0.0.1" {
		t.Fatalf("%+v", code)
	}
	if out := r.ok(r.agent, "add", "--json", code.Code); out != "{\n  \"name\": \"box\"\n}\n" {
		t.Fatal(out)
	}
	var peers []struct{ ID, Name, Mode string }
	var none []any
	read(&peers, "peers")
	read(&none, "running")
	read(&none, "approve")
	if len(peers) != 1 || peers[0].Mode != "full" || none == nil {
		t.Fatal(peers, none)
	}
	var rights struct {
		Rights struct{ Mode string }
	}
	read(&rights, "mode", "read-only", "--for", peers[0].ID)
	if rights.Rights.Mode != "read-only" {
		t.Fatal(rights)
	}
	r.fails("read-only", r.agent, "run", "box", "x")
	if out := r.ok(r.target, "log", "-n", "1", "--json"); strings.Count(out, "\n") != 1 || !strings.Contains(out, "refused") {
		t.Fatal(out)
	}
}

func TestDeny(t *testing.T) {
	r := newRig(t)
	r.ok(r.agent, "add", r.share("--mode", "host"))
	out, _ := r.hop(r.agent, "run", "--host", "box", "date")
	id := regexp.MustCompile(`hop approve ([0-9a-f]{8})`).FindStringSubmatch(out)
	if id == nil {
		t.Fatal(out)
	}
	r.ok(r.target, "approve", "--deny", id[1])
	r.fails("refused this command", r.agent, "run", "--host", "box", "date")
	r.fails("is waiting", r.target, "approve", id[1])
	r.fails("needs approval", r.agent, "run", "--host", "box", "date -u")
}
