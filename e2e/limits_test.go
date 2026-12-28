//go:build linux || darwin

package e2e

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// hungry takes 256 MB, and has them until it is ended.
const hungry = `awk 'BEGIN { s = "x"; for (i = 0; i < 28; i++) s = s s; system("sleep 60"); print length(s) }'`

func TestLimitsOfMemory(t *testing.T) {
	r := paired(t)
	full := func(args ...string) {
		t.Helper()
		if out, err := r.hop(r.target, append([]string{"mode", "full"}, args...)...); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	if out := r.ok(r.target, "mode"); !strings.Contains(out, "limits: 90% memory for each") {
		t.Fatal(out)
	}
	r.fails("use an amount of memory", r.target, "mode", "--max-memory", "much")

	jobs := func() (all []proto.Record) {
		t.Helper()
		if err := json.Unmarshal([]byte(r.ok(r.agent, "jobs", "--json", "box")), &all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	job := strings.TrimSpace(r.ok(r.agent, "start", "box", hungry))
	for began := time.Now(); ; time.Sleep(200 * time.Millisecond) {
		u := jobs()[0].Uses
		if u != nil && u.Memory > 200<<20 && u.Processes >= 2 {
			break
		}
		if time.Since(began) > 30*time.Second {
			t.Fatalf("%+v", u)
		}
	}
	r.ok(r.agent, "stop", "box", job)
	if u := jobs()[0].Uses; u != nil {
		t.Fatalf("one that ended uses %+v", u)
	}

	full("--max-memory", "100M", "--max-processes", "30")
	began := time.Now()
	r.fails("it needed more than 100 MB of memory", r.agent, "run", "box", hungry)
	if took := time.Since(began); took > 30*time.Second {
		t.Fatal(took)
	}
	if end := jobs()[0].End; end == nil || end.Reason != proto.EndTooMuch {
		t.Fatalf("%+v", end)
	}
	// Much output and much of the disk is not much memory.
	if out := r.ok(r.agent, "run", "box", "head -c 300000000 /dev/zero | wc -c"); strings.TrimSpace(out) != "300000000" {
		t.Fatal(out)
	}

	// In a cgroup, the kernel starts no more. Elsewhere the keeper stops the session.
	const many = "i=0; while [ $i -lt 60 ]; do sleep 5 & i=$((i+1)); done; echo started all; wait"
	if out, err := r.hop(r.agent, "run", "box", many); err == nil {
		t.Fatal(out)
	}
	full("--max-memory", "off", "--max-processes", "0")
	r.ok(r.agent, "run", "box", many)
}

// The kernel holds the limits when it may: hop is root, and not in a container.
func TestLimitsInCgroup(t *testing.T) {
	if os.Getenv("HOP_TEST_CGROUP") == "" {
		t.Skip("needs root on a machine with cgroups: set HOP_TEST_CGROUP=1")
	}
	// GitHub starts its jobs with 500 already. What hop starts must differ from hop itself.
	if err := os.WriteFile("/proc/self/oom_score_adj", []byte("0"), 0); err != nil {
		t.Fatal(err)
	}
	r := paired(t)
	if out, err := r.hop(r.target, "mode", "full"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out := r.ok(r.agent, "run", "box", "cat /proc/self/cgroup /proc/self/oom_score_adj; echo parent: $(cat /proc/$PPID/oom_score_adj)")
	if !strings.Contains(out, "0::/hop/") || !strings.Contains(out, "\n500\n") || !strings.Contains(out, "parent: 0") {
		t.Fatal(out)
	}
	// Other tests have groups of their own at the same time.
	_, id, _ := strings.Cut(out, "0::/hop/")
	id, _, _ = strings.Cut(id, "\n")
	if _, err := os.Stat("/sys/fs/cgroup/hop/" + id); !os.IsNotExist(err) {
		t.Fatalf("the group of %s stayed: %v", id, err)
	}
}
