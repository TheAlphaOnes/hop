//go:build linux || darwin

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// conforms runs the kit of spec/conformance against a gate.
func (r *rig) conforms(level string, gate ...string) {
	r.t.Helper()
	kit := filepath.Join(r.dir, "conformance")
	if out, err := exec.Command("go", "build", "-o", kit, "../spec/conformance").CombinedOutput(); err != nil {
		r.t.Fatalf("%v\n%s", err, out)
	}
	out, err := exec.Command(kit, append([]string{"--level", level, "--"}, gate...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("%v\n%s", err, out)
	}
	if level == "terminal" && !strings.Contains(string(out), ", 0 not for this gate") {
		r.t.Fatalf("hop has to have all levels\n%s", out)
	}
}

// ownGate is the command that sshd and hop serve start for the paired computer.
func (r *rig) ownGate() []string {
	s := &machine.State{}
	if err := store.LoadJSON(filepath.Join(r.target, "machine.json"), s); err != nil || len(s.Peers) != 1 {
		r.t.Fatal(err, s.Peers)
	}
	for id := range s.Peers {
		return []string{r.bin, "--home", r.target, "gate", "--peer", id}
	}
	return nil
}

func TestConformanceWithFullRights(t *testing.T) {
	r := fullRig(t)
	r.conforms("terminal", r.ownGate()...)
}

func TestConformanceInTheSandbox(t *testing.T) {
	r := paired(t)
	if sandbox.Kind() == sandbox.Builtin {
		t.Skip("the built-in sandbox has no terminals")
	}
	r.conforms("terminal", r.ownGate()...)
}

// The protocol is not only for hop: here the machine is a small program in
// another language, and the client is hop.
func TestAnotherGate(t *testing.T) {
	for file, program := range map[string]string{"gate.py": "python3", "gate.mjs": "node"} {
		t.Run(file, func(t *testing.T) { testAnotherGate(t, program, file) })
	}
}

func testAnotherGate(t *testing.T, program, file string) {
	runs, err := exec.LookPath(program)
	if err != nil {
		t.Skip("no " + program)
	}
	gate, err := filepath.Abs("../spec/examples/" + file)
	if err != nil {
		t.Fatal(err)
	}
	r := newRigVia(t, false)
	r.conforms("core", runs, gate)

	r.ok(r.agent, "add", r.share("--mode", "read-only"))
	lines, err := os.ReadFile(r.authorized)
	if err != nil {
		t.Fatal(err)
	}
	theirs := regexp.MustCompile(`command="[^"]*"`).ReplaceAllLiteralString(string(lines), `command="`+runs+" '"+gate+`'"`)
	if theirs == string(lines) {
		t.Fatalf("no command in %s", lines)
	}
	if err := os.WriteFile(r.authorized, []byte(theirs), 0o600); err != nil {
		t.Fatal(err)
	}

	os.RemoveAll(filepath.Join(r.agent, "ssh")) // the shared connection would still start hop

	if out := r.ok(r.agent, "info", "box"); !strings.Contains(out, "mode: full") {
		t.Fatal(out) // hop itself would say read-only
	}
	if out := r.ok(r.agent, "run", "box", "echo from another"); out != "from another\n" {
		t.Fatalf("%q", out)
	}
	if out, err := r.hop(r.agent, "run", "box", "echo bad >&2; exit 9"); err == nil || !strings.Contains(out, "bad") || err.(*exec.ExitError).ExitCode() != 9 {
		t.Fatalf("%v %q", err, out)
	}
	cmd := exec.Command(r.bin, "--home", r.agent, "exec", "box", "--", "tr", "a-z", "A-Z")
	cmd.Stdin = strings.NewReader(strings.Repeat("through\n", 50000))
	if out, err := cmd.Output(); err != nil || string(out) != strings.Repeat("THROUGH\n", 50000) {
		t.Fatalf("%v, %d bytes", err, len(out))
	}
	r.fails("unknown request", r.agent, "jobs", "box")
}

func TestInfoTellsWhatTheGateCan(t *testing.T) {
	r := fullRig(t)
	var info struct{ Can []string }
	if err := json.Unmarshal([]byte(r.ok(r.agent, "info", "--json", "box")), &info); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"agent", "attach", "connect", "info", "start", "terminal"} {
		if !slices.Contains(info.Can, want) {
			t.Fatalf("no %s in %v", want, info.Can)
		}
	}
}
