//go:build linux || darwin

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func (r *rig) open(port string) string {
	r.t.Helper()
	cmd := exec.Command(r.bin, "--home", r.agent, "open", "box:"+port)
	out, err := cmd.StdoutPipe()
	if err != nil {
		r.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	line, _ := bufio.NewReader(out).ReadString('\n')
	if !strings.HasPrefix(line, "http://localhost:") {
		r.t.Fatalf("%q", line)
	}
	return strings.TrimSpace(line)
}

func TestOpen(t *testing.T) {
	r := fullRig(t)
	big := strings.Repeat("0123456789", 200_000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		fmt.Fprint(w, len(b), " ", big)
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	url := r.open(port)
	results := make(chan error, 8)
	for range cap(results) { // as a browser does
		go func() {
			answer, err := http.Post(url, "text/plain", strings.NewReader(big))
			if err == nil {
				b, _ := io.ReadAll(answer.Body)
				answer.Body.Close()
				if string(b) != fmt.Sprint(len(big), " ", big) {
					err = fmt.Errorf("got %d bytes", len(b))
				}
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	r.fails("say which port", r.agent, "open", "box")
	var ports []proto.Port
	if err := json.Unmarshal([]byte(r.ok(r.agent, "ports", "--json", "box")), &ports); err != nil {
		t.Fatal(err)
	}
	found := false
	for i, p := range ports {
		if i > 0 && ports[i-1].Port >= p.Port {
			t.Errorf("not one for each port, in order: %v", ports)
		}
		if fmt.Sprint(p.Port) == port {
			found = p.Address == "127.0.0.1" && p.PID == os.Getpid() && p.Program != ""
		}
		if r.direct && fmt.Sprint(p.Port) == r.port {
			t.Error("the port of hop serve is listed")
		}
	}
	if !found {
		t.Fatalf("the server on %s is missing: %+v", port, ports)
	}
	if out := r.ok(r.agent, "ports", "box"); !strings.Contains(out, port+"  ") {
		t.Fatal(out)
	}
	for _, mode := range []string{"read-only", "host"} {
		id := strings.Fields(r.ok(r.target, "peers"))[0]
		if out, err := r.hop(r.target, "mode", mode, "--for", id); err != nil {
			t.Fatal(out)
		}
		r.fails("may not reach the ports", r.agent, "open", "box:"+port)
		r.fails("may not reach the ports", r.agent, "open", "box")
		r.fails("may not reach the ports", r.agent, "ports", "box")
	}
}
