//go:build linux || darwin

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// What agents must be told, without a real browser.
func TestAgentBrowser(t *testing.T) {
	r, _ := agentRig(t)
	bin := filepath.Join(r.dir, "agents") // the sandbox can read it, because of the login
	program := func(name string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const config = `--mcp-config {"mcpServers":{"browser":{"command":"agent-browser","args":["mcp"]}}} --session-id `
	if out, _ := r.hop(r.agent, "agent", "box", "claude", "x"); strings.Contains(out, "--mcp-config") {
		t.Fatal(out)
	}
	if runtime.GOOS == "darwin" {
		r.fails("sandbox of a Mac has no browser", r.agent, "agent", "--browser", "box", "claude", "x")
	} else {
		if _, err := exec.LookPath("agent-browser"); err != nil {
			r.fails("agent-browser is not on this machine", r.agent, "agent", "--browser", "box", "claude", "x")
		}
		program("agent-browser")
		program("chromium")
		if out, _ := r.hop(r.agent, "agent", "--browser", "box", "claude", "x"); !strings.Contains(out, config) {
			t.Fatal(out)
		}
	}
	program("agent-browser")
	r.ok(r.target, "mode", "full")
	if out, _ := r.hop(r.agent, "agent", "--browser", "box", "claude", "x"); !strings.Contains(out, config) {
		t.Fatal(out)
	}
}

// It plays Claude Code: it starts the MCP server that it was told to, and looks at an app.
const browsingClaude = `#!/usr/bin/env python3
import json, subprocess, sys, time, urllib.request
server = json.loads(sys.argv[sys.argv.index("--mcp-config") + 1])["mcpServers"]["browser"]
app = subprocess.Popen(["python3", "-m", "http.server", "8765", "--bind", "127.0.0.1"], stderr=subprocess.DEVNULL)
time.sleep(1)
p = subprocess.Popen([server["command"], *server["args"]], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
n = 0
def ask(method, params):
    global n
    n += 1
    p.stdin.write(json.dumps({"jsonrpc": "2.0", "id": n, "method": method, "params": params}) + "\n")
    p.stdin.flush()
    for line in p.stdout:
        m = json.loads(line)
        if m.get("id") == n:
            return m["result"]
    sys.exit("the browser ended")
def use(tool, **arguments):
    r = ask("tools/call", {"name": "agent_browser_" + tool, "arguments": arguments})
    print(tool, [c.get("text", c["type"])[:300] for c in r["content"]], flush=True)
ask("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "test", "version": "0"}})
p.stdin.write('{"jsonrpc":"2.0","method":"notifications/initialized"}\n')
use("open", url="http://localhost:8765")
use("fill", selector="#name", text="Ada")
use("click", selector="button")
use("get_text", selector="p")
use("screenshot")
for site in ["https://example.com", "https://example.org"]:
    use("open", url=site)
    use("get_title")
app.kill()
`

// With a real agent-browser and Chrome, which the owner installed.
func TestAgentBrowserReal(t *testing.T) {
	if os.Getenv("HOP_TEST_BROWSER") == "" {
		t.Skip("needs agent-browser, Chrome and the internet: set HOP_TEST_BROWSER=1")
	}
	r, _ := agentRig(t)
	if err := os.WriteFile(filepath.Join(r.dir, "agents", "claude"), []byte(browsingClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	r.ok(r.target, "allow", "agent-browser")
	r.ok(r.target, "network", "example.com")
	page := `<title>App</title><input id=name><button onclick="document.querySelector('p').textContent='Hello '+document.querySelector('#name').value">Greet</button><p>`
	r.ok(r.agent, "run", "box", "mkdir app && cat > app/index.html <<'E'\n"+page+"\nE")
	look := func(sites ...string) {
		t.Helper()
		out, err := r.hop(r.agent, "agent", "--browser", "--dir", "app", "box", "claude", "look")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, want := range append(sites, "Hello Ada", "'image'", "get_title ['Example Domain']") {
			if !strings.Contains(out, want) {
				t.Fatalf("no %q in\n%s", want, out)
			}
		}
		t.Log(out)
	}
	look("ERR_") // example.org is not allowed
	if out := r.ok(r.agent, "files", "box", ".agent-browser/tmp/screenshots"); !strings.Contains(out, ".png") {
		t.Fatalf("the pictures are not where the guide says: %s", out)
	}
	r.ok(r.target, "mode", "full")
	look()
}
