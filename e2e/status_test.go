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
	"time"
)

type status struct {
	Machines []struct {
		Name, Via, Mode, Hop, Error, Code string
		Seen                              time.Time
		Online                            bool
	}
	Here *struct {
		Listens, Mode   string
		Access, Waiting int
	}
	Problems []struct{ What, Fix string }
}

func (r *rig) status(home string, args ...string) (s status) {
	r.t.Helper()
	cmd := exec.Command(r.bin, append([]string{"--home", home, "status", "--json"}, args...)...)
	cmd.Env = append(os.Environ(), "HOME="+r.dir, "PATH=/usr/bin:/bin") // without the agents of whoever runs this
	out, _ := cmd.Output()
	if err := json.Unmarshal(out, &s); err != nil {
		r.t.Fatalf("%v\n%s", err, out)
	}
	s.Problems = slices.DeleteFunc(s.Problems, func(p struct{ What, Fix string }) bool {
		return strings.Contains(p.What, "is overloaded") // the tests themselves can do that
	})
	return s
}

func TestStatus(t *testing.T) {
	r := newRigVia(t, true)
	r.ok(r.agent, "add", r.share("--mode", "full"))
	s := r.status(r.agent)
	if len(s.Machines) != 1 || !s.Machines[0].Online || s.Machines[0].Via != "direct" || s.Machines[0].Mode != "full" || s.Here != nil || len(s.Problems) != 0 {
		t.Fatalf("%+v", s)
	}
	if s := r.status(r.target); s.Here == nil || s.Here.Access != 1 || s.Here.Listens != "127.0.0.1:"+r.port || len(s.Problems) != 0 {
		t.Fatalf("%+v", s)
	}
	r.ok(r.agent, "status", "box")

	r.server.Process.Kill()
	r.server.Wait()
	s = r.status(r.agent)
	if s.Machines[0].Online || time.Since(s.Machines[0].Seen) > time.Minute || s.Machines[0].Code != "unreachable" || len(s.Problems) != 1 || !strings.Contains(s.Problems[0].Fix, "hop serve") {
		t.Fatalf("%+v", s)
	}
	r.fails("does not answer", r.agent, "status", "box") // so that scripts can ask
	if s := r.status(r.target); len(s.Problems) != 1 || !strings.Contains(s.Problems[0].What, "does not listen") {
		t.Fatalf("%+v", s)
	}
	r.serve()
	r.ok(r.target, "revoke", regexp.MustCompile(`[0-9a-f]{8}`).FindString(r.ok(r.target, "peers")))
	if s := r.status(r.agent); s.Machines[0].Code != "no_access" {
		t.Fatalf("%+v", s)
	}
}

func TestSetup(t *testing.T) {
	r := newRigVia(t, true)
	home := filepath.Join(r.dir, "person")
	os.MkdirAll(filepath.Join(home, ".cursor"), 0o755)
	config := filepath.Join(home, ".cursor", "mcp.json")
	os.WriteFile(config, []byte(`{"mcpServers":{"mine":{"url":"x"}}}`), 0o600)
	setup := func(args ...string) (string, error) {
		cmd := exec.Command(r.bin, append([]string{"--home", r.agent, "setup"}, args...)...)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for range 2 {
		if out, err := setup("cursor"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	b, _ := os.ReadFile(config)
	var c struct {
		MCPServers map[string]struct {
			URL, Command string
			Args         []string
		}
	}
	if err := json.Unmarshal(b, &c); err != nil || c.MCPServers["mine"].URL != "x" || c.MCPServers["hop"].Command != r.bin || c.MCPServers["hop"].Args[0] != "mcp" {
		t.Fatalf("%v\n%s", err, b)
	}
	if _, err := os.Stat(filepath.Join(home, ".cursor", "skills", "hop", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	// Zed begins with a file that has comments.
	config = filepath.Join(home, ".config", "zed", "settings.json")
	os.MkdirAll(filepath.Dir(config), 0o755)
	os.WriteFile(config, []byte("// Zed settings\n{\n  \"size\": 16, // mine\n}\n"), 0o600)
	var before []byte
	for i := range 2 {
		if out, err := setup("zed"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		b, _ := os.ReadFile(config)
		if text := string(b); !strings.Contains(text, "// Zed settings\n") || !strings.Contains(text, "// mine\n  \"context_servers\": {\n    \"hop\": {") ||
			i == 1 && text != string(before) {
			t.Fatal(text)
		}
		before = b
	}
	if out, err := setup("windsurf"); err == nil || !strings.Contains(out, "not installed") {
		t.Fatal(out)
	}
	if out, err := setup(); err == nil || !strings.Contains(out, "name the agents") { // nobody to ask
		t.Fatal(out)
	}
}

// A word in backticks would be shown as the name of the value.
func TestHelpNamesValues(t *testing.T) {
	r := newRigVia(t, true)
	for _, c := range []string{"mode", "share", "network", "login", "allow"} {
		if out := r.ok(r.target, c, "--help"); strings.Contains(out, "--for hop") || strings.Contains(out, "--mode hop") || strings.Contains(out, "--network hop") {
			t.Error(out)
		}
	}
}
