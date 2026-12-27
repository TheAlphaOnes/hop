//go:build linux || darwin

package e2e

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNotify(t *testing.T) {
	r := newRig(t)
	got := make(chan string, 9)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		got <- string(b)
	}))
	defer server.Close()
	next := func(want string) {
		t.Helper()
		select {
		case text := <-got:
			if !strings.HasPrefix(text, want) || strings.Contains(text, "TOPSECRET") {
				t.Fatalf("%q", text)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("nobody told: " + want)
		}
	}
	r.fails("such as https", r.target, "config", "notify", "ntfy.sh/x")
	r.ok(r.target, "config", "name", "web")
	r.ok(r.target, "config", "notify", server.URL)
	next("hop can reach you")
	r.ok(r.agent, "add", r.share("--mode", "full"))
	r.ok(r.agent, "run", "box", "echo short") // nobody wants to hear about that
	r.ok(r.target, "config", "notify-after", "1")
	r.ok(r.agent, "start", "box", "sleep 1.2; echo TOPSECRET; exit 3")
	next("web: a job failed with exit code 3 after ")
	r.ok(r.target, "mode", "host", "--for", strings.Fields(r.ok(r.target, "peers"))[0])
	for range 2 { // told once
		r.fails("needs approval", r.agent, "run", "--host", "box", "echo TOPSECRET")
	}
	next("web: a command waits for your yes: hop approve ")
	// Nobody there, and the job still ends as it should.
	server.Close()
	r.ok(r.target, "mode", "full", "--for", strings.Fields(r.ok(r.target, "peers"))[0])
	r.ok(r.agent, "run", "box", "sleep 1.1")
	eventually(t, func() bool { return strings.Contains(r.ok(r.target, "log"), `"notify"`) })
	if len(got) > 0 {
		t.Fatal(<-got)
	}
}
