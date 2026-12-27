//go:build linux || darwin

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/sandbox"
)

// Full rights need no sandbox, so these tests run everywhere.
func fullRig(t *testing.T) *rig {
	r := newRig(t)
	r.ok(r.agent, "add", r.share("--mode", "full"))
	return r
}

func TestFullAsksNothing(t *testing.T) {
	r := fullRig(t)
	read := "cat '" + r.secret + "'"
	for _, args := range [][]string{
		{"run", "box", read},
		{"run", "--host", "box", read},
		{"run", "--dir", r.dir, "box", "cat secret.txt"},
		{"exec", "box", "--", "cat", r.secret},
	} {
		if out := r.ok(r.agent, args...); !strings.Contains(out, "TOPSECRET") {
			t.Fatal(args, out)
		}
	}
	if out := r.ok(r.agent, "run", "--env", "COLOR=green", "box", "echo $COLOR; pwd"); out != "green\n"+r.ws+"\n" {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "info", "box"); !strings.Contains(out, "mode: full") {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "run", "box", "command -v hop"); !strings.Contains(out, "/hop\n") {
		t.Fatal(out)
	}
	// It is in the log all the same.
	if out := r.ok(r.target, "log"); !strings.Contains(out, "secret.txt") {
		t.Fatal(out)
	}
}

// A code with full rights gives them to who uses it, and to nobody else.
func TestFullIsOnlyForItsCode(t *testing.T) {
	r := newRig(t)
	other := filepath.Join(r.dir, "other home")
	r.ok(r.target, "mode", "read-only")
	r.ok(r.agent, "add", r.share("--mode", "full"))
	r.ok(other, "add", r.share())
	r.fails("read-only", other, "run", "box", "echo hi")
	r.ok(r.agent, "run", "box", "echo hi")
	r.fails("read-only", other, "run", "--host", "box", "echo hi")
}

func TestFullCanBeTakenAway(t *testing.T) {
	r := fullRig(t)
	r.ok(r.agent, "start", "box", ticker)
	r.waitFile("tick")
	r.ticks(true)
	id := regexp.MustCompile(`[0-9a-f]{8}`).FindString(r.ok(r.target, "peers"))
	r.ok(r.target, "mode", "read-only", "--for", id)
	r.ticks(false)
	r.fails("read-only", r.agent, "run", "box", "echo hi")
}

// Not as a job that seems to run.
func TestMissingAgentIsToldAtOnce(t *testing.T) {
	r := newRigVia(t, true)
	r.server.Process.Kill()
	r.server.Wait()
	r.server = exec.Command(r.bin, "--home", r.target, "serve") // without the agents of this computer
	r.server.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + r.dir}
	if err := r.server.Start(); err != nil {
		t.Fatal(err)
	}
	r.reachable()
	r.ok(r.agent, "add", r.share("--mode", "full"))
	if sandbox.HasProgram("codex", nil, false) {
		t.Skip("codex is a program of this system")
	}
	r.fails("codex is not on this machine", r.agent, "agent", "-d", "box", "codex", "do it")
	if out := r.ok(r.agent, "jobs", "--json"); out != "[]\n" {
		t.Fatal(out)
	}
}

// On a server, an agent is often installed and logged in already.
func TestFullAgentUsesTheLoginOfTheMachine(t *testing.T) {
	r := newRig(t)
	bin := filepath.Join(r.dir, "agents")
	os.Mkdir(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho \"works in $PWD, base:$ANTHROPIC_BASE_URL\"\ncat \"$OLD_LOGIN\"\n"), 0o755)
	r.ok(r.agent, "add", r.share("--mode", "full"))
	allow := exec.Command(r.bin, "--home", r.target, "allow", "claude")
	allow.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if out, err := allow.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	id := regexp.MustCompile(`[0-9a-f]{8}`).FindString(r.ok(r.target, "peers"))
	allow = exec.Command(r.bin, "--home", r.target, "allow", "--for", id, "claude")
	allow.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if out, err := allow.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out := r.ok(r.agent, "agent", "--env", "OLD_LOGIN="+r.secret, "box", "claude", "do it"); !strings.Contains(out, "works in "+r.ws+", base:\n") || !strings.Contains(out, "TOPSECRET") {
		t.Fatal(out)
	}
}
