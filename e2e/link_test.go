//go:build linux || darwin

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Three computers: this one has full rights on web and db, and links them.
func TestLink(t *testing.T) {
	web := newRig(t)
	db := oneMoreRig(t, web.direct)
	web.ok(web.agent, "add", "--name", "web", web.share())
	web.ok(web.agent, "add", "--name", "db", db.share())
	mode := func(r *rig, args ...string) {
		t.Helper()
		if out, err := r.hop(r.target, append([]string{"mode"}, args...)...); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	mode(web, "full")
	mode(db, "read-only")
	web.fails("no full rights on db", web.agent, "link", "web", "db")
	mode(db, "full")
	web.fails("between two machines", web.agent, "link", "web", "web")
	db.fails("starts this from another computer", db.target, "share", "--link", "--address", "127.0.0.1")

	peers := func() (all []struct{ ID, Name, Under, Mode string }) {
		t.Helper()
		if err := json.Unmarshal([]byte(db.ok(db.target, "peers", "--json")), &all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	me := peers()[0].ID
	if out := web.ok(web.agent, "link", "--mode", "host", "web", "db"); !strings.Contains(out, "with the rights: host") {
		t.Fatal(out)
	}
	if log := web.ok(web.target, "log"); strings.Contains(log, "hop_") {
		t.Fatalf("the code is in the log:\n%s", log)
	}
	web.fails("already have a machine called db", web.agent, "link", "web", "db")
	all := peers()
	if len(all) != 2 || all[1].Under != me || all[1].Mode != "host" {
		t.Fatalf("%+v", all)
	}
	linked := all[1].ID
	// From web, as an agent there would.
	onDB := func(command string) (string, error) {
		return web.hop(web.agent, "run", "web", `"$HOP_BIN" run --host db '`+command+`'`)
	}
	if out, err := onDB("echo hi"); err == nil || !strings.Contains(out, "approval") {
		t.Fatalf("the mode of the link does not count: %v %s", err, out)
	}

	// More for the link is no more than what this computer has.
	mode(db, "--for", linked, "full")
	if out, err := onDB("echo depth $HOP_DEPTH"); err != nil || !strings.Contains(out, "depth 2") {
		t.Fatalf("%v %s", err, out)
	}
	web.fails("came through 4 machines", web.agent, "run", "web", `HOP_DEPTH=4 "$HOP_BIN" run db true`)
	web.ok(web.agent, "run", "web", `"$HOP_BIN" start db '`+ticker+`'`)
	db.waitFile("tick")
	mode(db, "--for", me, "read-only")
	db.ticks(false)
	if out, err := onDB("echo hi"); err == nil || !strings.Contains(out, "read-only") {
		t.Fatalf("a link has more rights than who made it: %v %s", err, out)
	}
	mode(db, "--for", me, "full")
	if out, err := onDB("echo hi"); err != nil {
		t.Fatalf("%v %s", err, out)
	}

	web.ok(web.agent, "link", "--remove", "web", "db")
	if all := peers(); len(all) != 1 {
		t.Fatalf("%+v", all)
	}
	web.ok(web.agent, "link", "--mode", "full", "web", "db")
	web.ok(web.agent, "remove", "db") // and with it all that came through this computer
	if all := peers(); len(all) != 0 {
		t.Fatalf("%+v", all)
	}
	if keys, _ := os.ReadFile(db.authorized); strings.Contains(string(keys), "hop-peer-") {
		t.Fatalf("a key stayed:\n%s", keys)
	}
	if out, err := onDB("echo hi"); err == nil {
		t.Fatal(out)
	}
}

func TestAgentWithMachines(t *testing.T) {
	r, _ := agentRig(t)
	r.fails("only with full rights", r.agent, "agent", "--machines", "box", "claude", "x")
	r.ok(r.target, "mode", "full")
	began := time.Now()
	out, _ := r.hop(r.agent, "agent", "--machines", "box", "claude", "x")
	if want := `--mcp-config {"mcpServers":{"hop":{"command":"` + filepath.Join(r.dir, "bin", "hop") + `","args":["mcp"]}}}`; !strings.Contains(out, want) {
		t.Fatalf("after %s, no %s in\n%s", time.Since(began), want, out)
	}
}
