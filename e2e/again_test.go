//go:build linux || darwin

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func (r *rig) sessions() (all []proto.Record) {
	r.t.Helper()
	if err := json.Unmarshal([]byte(r.ok(r.agent, "jobs", "--json", "box")), &all); err != nil {
		r.t.Fatal(err)
	}
	return all
}

// until waits for the jobs to be as wanted.
func (r *rig) until(what string, fits func([]proto.Record) bool) []proto.Record {
	r.t.Helper()
	for began := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		all := r.sessions()
		if fits(all) {
			return all
		}
		if time.Since(began) > 20*time.Second {
			r.t.Fatalf("%s: %+v", what, all)
		}
	}
}

// keeperOf finds the process that holds a session.
func (r *rig) keeperOf(id string) int {
	r.t.Helper()
	out, _ := exec.Command("pgrep", "-f", "keeper "+id).Output()
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		r.t.Fatalf("keeper of %s: %q", id, out)
	}
	return pid
}

// lose ends jobs as a machine does that loses its power: nobody can note anything.
func (r *rig) lose(ids ...string) {
	r.t.Helper()
	r.server.Process.Kill()
	r.server.Wait()
	for _, id := range ids {
		syscall.Kill(r.keeperOf(id), syscall.SIGKILL)
	}
}

func (r *rig) startAgainable(command string) string {
	r.t.Helper()
	return strings.TrimSpace(r.ok(r.agent, "start", "--restart", "box", command))
}

func TestJobsAfterARestart(t *testing.T) {
	r := newRigVia(t, true)
	r.ok(r.agent, "add", r.share("--mode", "full"))
	count := filepath.Join(r.dir, "count")
	again := r.startAgainable("echo $SECRET >> '" + count + "'; sleep 60")
	usual := r.job(r.agent, "sleep 60")
	over := r.startAgainable("true")
	stopped := r.startAgainable("sleep 60")
	r.ok(r.agent, "stop", "box", stopped)
	r.until("start", func(all []proto.Record) bool {
		b, _ := os.ReadFile(count)
		return len(b) == 1 && all[1].ID == over && !all[1].Lives()
	})

	r.lose(again, usual)
	r.serve()
	all := r.until("again", func(all []proto.Record) bool { return len(all) == 5 && all[0].State == proto.StateRunning })
	if all[0].Replaces != again || strings.Join(all[0].Command, " ") != strings.Join(all[4].Command, " ") {
		t.Fatalf("%+v", all[0])
	}
	r.until("ran again", func([]proto.Record) bool { b, _ := os.ReadFile(count); return len(b) == 2 })
	for _, old := range all[1:] {
		switch {
		case old.Lives():
			t.Errorf("%s runs", old.ID)
		case old.ID == again && (old.End.Reason != proto.EndLost || !strings.Contains(old.End.Message, all[0].ID)):
			t.Errorf("%+v", old.End)
		case old.ID == usual && old.End.Reason != proto.EndLost:
			t.Errorf("%+v", old.End)
		}
	}

	// To ask once more changes nothing.
	r.ok(r.target, "again")
	if got := r.sessions(); len(got) != 5 {
		t.Fatalf("%+v", got)
	}

	// A machine that shuts down tells all processes to end.
	syscall.Kill(r.keeperOf(all[0].ID), syscall.SIGTERM)
	r.until("shutdown", func(all []proto.Record) bool { return !all[0].Lives() && all[0].End.Reason == proto.EndLost })
	r.ok(r.target, "again")
	third := r.until("again", func(all []proto.Record) bool { return len(all) == 6 && all[0].State == proto.StateRunning })[0]
	if third.Replaces != all[0].ID {
		t.Fatalf("%+v", third)
	}

	// The program can be faster than the keeper, as when it gets the same signal.
	syscall.Kill(third.PID, syscall.SIGTERM)
	time.Sleep(100 * time.Millisecond)
	syscall.Kill(r.keeperOf(third.ID), syscall.SIGTERM)
	r.until("shutdown", func(all []proto.Record) bool { return !all[0].Lives() && all[0].End.Reason == proto.EndLost })

	// What may be the cause of all these restarts does not start for ever.
	for n := 7; n <= 8; n++ {
		r.ok(r.target, "again")
		now := r.until("again", func(all []proto.Record) bool { return len(all) == n && all[0].State == proto.StateRunning })
		syscall.Kill(r.keeperOf(now[0].ID), syscall.SIGKILL)
	}
	r.ok(r.target, "again")
	if last := r.sessions(); len(last) != 8 || !strings.Contains(last[0].End.Message, "5 times within an hour") {
		t.Fatalf("%+v", last[0])
	}
}

// Only the rights of now count, and not those of the start.
func TestRestartAsksForTheRightsAgain(t *testing.T) {
	r := newRigVia(t, true)
	r.ok(r.agent, "add", r.share("--mode", "full"))
	peer := regexp.MustCompile(`[0-9a-f]{8}`).FindString(r.ok(r.target, "peers"))
	touch := filepath.Join(r.dir, "touched")
	id := r.startAgainable("echo x >> '" + touch + "'; sleep 60")
	r.until("start", func([]proto.Record) bool { _, err := os.Stat(touch); return err == nil })
	r.lose(id)
	r.ok(r.target, "mode", "read-only")
	r.serve()
	r.until("refused", func(all []proto.Record) bool { return strings.Contains(all[0].End.Message, "read-only") })

	r.ok(r.target, "mode", "full", "--for", peer)
	id = r.startAgainable("echo x >> '" + touch + "'; sleep 60")
	r.until("start", func(all []proto.Record) bool { b, _ := os.ReadFile(touch); return len(b) == 4 })
	r.lose(id)
	r.ok(r.target, "revoke", peer)
	r.ok(r.target, "again")
	r.ok(r.target, "again")
	if b, _ := os.ReadFile(touch); len(b) != 4 {
		t.Fatalf("it ran after the revoke: %q", b)
	}
	r.serve()
}

func TestRestartIsOnlyForJobs(t *testing.T) {
	r := newRigVia(t, true)
	r.ok(r.agent, "add", r.share("--mode", "host"))
	r.fails("can't start again by itself", r.agent, "start", "--restart", "--host", "box", "true")
	for _, more := range []string{`"input":true,"keep":60`, `"keep":0`, `"keep":60,"terminal":{"cols":80,"rows":24,"name":"xterm"}`} {
		f := r.watch(r.agent, `{"v":1,"op":"start","machine":"box","restart":true,"command":["true"],`+more+`}`).next()
		if f.Error == nil || f.Error.Code != proto.BadRequest {
			t.Errorf("%s: %+v", more, f)
		}
	}
	// Through SSH, and with a folder of its own, nothing would start hop there.
	ssh := oneMoreRig(t, false)
	ssh.ok(ssh.agent, "add", ssh.share("--mode", "full"))
	ssh.fails("nothing on this machine would start the job again", ssh.agent, "start", "--restart", "box", "true")
}
