package e2e

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
)

// Over a socket such as that of systemd or Docker, a command could start
// programs outside of the sandbox. This holds for both sandboxes of Linux.
func TestLinuxSandboxIsAlone(t *testing.T) {
	r := paired(t)
	socket := filepath.Join(r.dir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	try := func(code string) string {
		t.Helper()
		return r.ok(r.agent, "run", "box", "python3 -c '"+code+"' 2>&1 || true")
	}
	if out := try(`import socket; socket.socket(socket.AF_UNIX).connect("` + socket + `")`); !strings.Contains(out, "FileNotFoundError") {
		t.Errorf("a socket outside: %q", out)
	}
	if out := try(`import socket; l = socket.create_server(("127.0.0.1", 0)); socket.create_connection(l.getsockname()); print("reached")`); out != "reached\n" {
		t.Errorf("its own server: %q", out)
	}
	if out := try(`import os; print(len([p for p in os.listdir("/proc") if p.isdigit()]) < 9)`); out != "True\n" {
		t.Errorf("sees processes of others: %q", out)
	}
	if out := try(`import os; os.kill(1, 0); print(os.path.exists("` + r.target + `/machine.json"))`); out != "False\n" {
		t.Errorf("sees hop's own files: %q", out)
	}
	if out := r.ok(r.agent, "run", "box", "echo one > /tmp/x && cat /tmp/x && sh -c 'exit 7'; echo $?"); out != "one\n7\n" {
		t.Errorf("/tmp: %q", out)
	}
}
