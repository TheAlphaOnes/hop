package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The agent of these tests: it tells what it got, and tries what it must not.
const fakeClaude = `#!/bin/sh
echo "args: $*"
echo "dir: $(basename "$PWD")"
env | grep -c REALKEY
api() { curl -s -m 10 -o - -w ' %{http_code}\n' -H "x-api-key: $1" "$ANTHROPIC_BASE_URL$2" -d '{}'; }
echo "model: $(api "$ANTHROPIC_API_KEY" "/v1/messages?beta=true")"
echo "files: $(api "$ANTHROPIC_API_KEY" /v1/files)"
echo "sneaky: $(api "$ANTHROPIC_API_KEY" /v1/models/../files)"
echo "guess: $(api wrong /v1/messages)"
echo work >> done.txt
case "$*" in *slowly*) echo waiting; sleep 30;; esac
exit 3
`

func agentRig(t *testing.T) (*rig, *sync.Map) {
	r := paired(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	calls := &sync.Map{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Store(q.Method+" "+q.URL.String(), q.Header.Get("X-Api-Key")+q.Header.Get("Authorization"))
		io.WriteString(w, "words of the model")
	}))
	t.Cleanup(api.Close)
	bin := filepath.Join(r.dir, "agents")
	os.Mkdir(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755)
	cmd := exec.Command(r.bin, "--home", r.target, "login", "claude", "--url", api.URL)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	cmd.Stdin = strings.NewReader("REALKEY\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return r, calls
}

func TestAgent(t *testing.T) {
	r, calls := agentRig(t)
	r.ok(r.agent, "run", "box", "git init -q -b main app && cd app && git -c user.name=a -c user.email=a@b commit -q --allow-empty -m first")

	out, err := r.hop(r.agent, "agent", "--dir", "app", "--branch", "--model", "m1", "box", "claude", "-fix $(id) 'it'")
	if err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("the exit code is lost: %v\n%s", err, out)
	}
	for _, want := range []string{"--model m1", "-- -fix $(id) 'it'", "\n0\n", "model: words of the model 200",
		"files: hop: agents can't use this part of the API\n 403", "guess: hop: this way out belongs to a sandbox\n 401"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "REALKEY") {
		t.Fatalf("the agent saw the key\n%s", out)
	}
	n := 0
	calls.Range(func(call, key any) bool {
		n++
		if call != "POST /v1/messages?beta=true" || key != "REALKEY" {
			t.Errorf("%s came with %q", call, key)
		}
		return true
	})
	if n != 1 {
		t.Fatalf("%d calls", n)
	}
	id := regexp.MustCompile(`job ([0-9a-f]+)`).FindStringSubmatch(out)[1]
	branch := branchOf(id)
	talk := regexp.MustCompile(`--session-id (\S+)`).FindStringSubmatch(out)
	if talk == nil {
		t.Fatal(out)
	}
	if !strings.Contains(out, "git fetch hop://box/app "+branch) {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "run", "box", "cd app && ls && git log --format=%an "+branch+" && git show "+branch+":done.txt"); out != "claude\na\nwork\n" {
		t.Fatalf("%q", out)
	}
	jobs := r.ok(r.agent, "jobs")
	if !strings.Contains(jobs, `claude: "-fix $(id) 'it'"  on `+branch) {
		t.Fatal(jobs)
	}

	// The next one goes on in the same place, with the same talk.
	out, _ = r.hop(r.agent, "agent", "--continue", id, "box", "claude", "more")
	if !strings.Contains(out, "--resume "+talk[1]) || !strings.Contains(out, "dir: app."+strings.ReplaceAll(branch, "/", "-")) {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "run", "box", "cd app && git show "+branch+":done.txt && git worktree list | wc -l"); strings.Join(strings.Fields(out), " ") != "work work 2" {
		t.Fatalf("%q", out)
	}

	// What it did until it was stopped is not lost.
	id = strings.Fields(r.ok(r.agent, "agent", "-d", "--dir", "app", "--branch", "box", "claude", "slowly"))[0]
	eventually(t, func() bool { return strings.Contains(r.ok(r.agent, "logs", "box", id), "waiting") })
	r.fails("still works", r.agent, "agent", "--continue", id, "box", "claude", "more")
	r.ok(r.agent, "stop", "box", id)
	if out := r.ok(r.agent, "run", "box", "git -C app show "+branchOf(id)+":done.txt"); out != "work\n" {
		t.Fatalf("%q", out)
	}

	r.fails("needs a repository", r.agent, "agent", "--branch", "box", "claude", "x")
	r.fails("can start claude and codex", r.agent, "agent", "box", "other", "x")
	r.fails("codex has no login", r.agent, "agent", "box", "codex", "x")
	r.fails("only for the sandbox", r.agent, "run", "--host", "--login", "claude", "box", "x")
	// Commands get the login only when they ask for it.
	if out := r.ok(r.agent, "run", "box", "env | grep -c ANTHROPIC || true"); out != "0\n" {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "run", "--login", "claude", "box", `curl -s -H "Authorization: Bearer $ANTHROPIC_API_KEY" $ANTHROPIC_BASE_URL/v1/messages -d x`); out != "words of the model" {
		t.Fatal(out)
	}
	r.ok(r.target, "logout", "claude")
	r.fails("has no login", r.agent, "agent", "box", "claude", "x")
	if log := r.ok(r.target, "log"); strings.Contains(log, "REALKEY") || !strings.Contains(log, "used the login") {
		t.Fatal(log)
	}
}

func TestNetworkByName(t *testing.T) {
	r := paired(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	serve := func(text string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			fmt.Fprint(w, text, q.Header.Get("Proxy-Authorization"))
		}))
		t.Cleanup(s.Close)
		return strings.TrimPrefix(s.URL, "http://")
	}
	open, closed := serve("OPEN"), serve("CLOSED")
	r.fails("not a host", r.target, "network", "github.com/x")
	r.fails("own network", r.target, "network", "127.0.0.1:80")
	r.ok(r.target, "network", "example.com", "*.example.org")
	// Only a test names this computer itself: here is no other one.
	r.change(func(s *State) { s.Hosts = append(s.Hosts, open) })

	get := func(options, addr string) string {
		out, _ := r.hop(r.agent, "run", "box", "curl -sS -m 8 "+options+" http://"+addr+" 2>&1")
		return out
	}
	for _, tunnel := range []string{"--noproxy ''", "--noproxy '' -p"} {
		if out := get(tunnel, open); out != "OPEN" {
			t.Fatalf("%s: %s", tunnel, out)
		}
		for _, addr := range []string{closed, "localhost:" + strings.Split(open, ":")[1], "169.254.169.254", "0x7f000001:" + strings.Split(closed, ":")[1]} {
			if out := get(tunnel, addr); strings.Contains(out, "OPEN") || strings.Contains(out, "CLOSED") || !strings.Contains(out, "not allowed") && !strings.Contains(out, "403") {
				t.Fatalf("%s %s: %s", tunnel, addr, out)
			}
		}
	}
	// Around the proxy, and through it without its password.
	if out := get("--noproxy '*'", open); strings.Contains(out, "OPEN") {
		t.Fatal(out)
	}
	if out := get("--noproxy '' -x $(echo $http_proxy | sed s/hop:.*@//)", open); !strings.Contains(out, "belongs to a sandbox") {
		t.Fatal(out)
	}
	log := r.ok(r.target, "log")
	if !strings.Contains(log, open) || !strings.Contains(log, "is not allowed") {
		t.Fatal(log)
	}
	if out := r.ok(r.agent, "info", "box"); !strings.Contains(out, "network: example.com *.example.org") {
		t.Fatal(out)
	}

	// The command still gets its signals, its exit code and its processes.
	if out, _ := r.hop(r.agent, "run", "--timeout", "1s", "box", "trap 'echo bye; exit' TERM; while :; do sleep 0.1; done"); !strings.Contains(out, "bye") {
		t.Fatal(out)
	}
	if _, err := r.hop(r.agent, "run", "box", "exit 7"); err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatal(err)
	}

	// Less network also counts for what runs.
	id := strings.TrimSpace(r.ok(r.agent, "start", "box", "sleep 60"))
	r.ok(r.target, "network", "example.com")
	if out := r.ok(r.agent, "jobs", "box"); !strings.Contains(out, id+"  ended") {
		t.Fatal(out)
	}
	r.ok(r.target, "network", "off")
	if out := get("", open); strings.Contains(out, "OPEN") {
		t.Fatal(out)
	}
}

func TestHostRules(t *testing.T) {
	for _, c := range []struct {
		rule, host, port string
		want             bool
	}{
		{"github.com", "github.com", "443", true},
		{"github.com", "github.com", "22", false},
		{"github.com", "api.github.com", "443", false},
		{"github.com", "evilgithub.com", "443", false},
		{"*.github.com", "api.github.com", "443", true},
		{"*.github.com", "github.com", "443", false},
		{"*.github.com", "evilgithub.com", "443", false},
		{"*.github.com", "github.com.evil.org", "443", false},
		{"GitHub.com.", "github.com", "80", true},
		{"example.com:8080", "example.com", "8080", true},
		{"example.com:8080", "example.com", "443", false},
		{"192.168.1.20:8080", "192.168.1.20", "8080", true},
		{"192.168.1.20", "192.168.1.21", "80", false},
		{"192.168.1.20", "::ffff:192.168.1.20", "80", true},
		{"[fd00::1]:81", "fd00::1", "81", true},
		{"fd00::1", "fd00::1", "443", true},
	} {
		rule, err := cleanHost(c.rule)
		if err != nil {
			t.Errorf("%s: %v", c.rule, err)
		} else if got := hostMatches(rule, c.host, c.port); got != c.want {
			t.Errorf("%s for %s:%s: %v", c.rule, c.host, c.port, got)
		}
	}
	for _, bad := range []string{"", "*", "*.com:x", "localhost", "a b.com", "http://a.com", "a.com/x", "a.*.com", "a.com:0", "127.0.0.1", "::1", "0.0.0.0", "2130706433"} {
		if r, err := cleanHost(bad); err == nil {
			t.Errorf("%q became %q", bad, r)
		}
	}
	for ip, want := range map[string]bool{"140.82.112.3": true, "2606:4700::1": true, "10.0.0.1": false, "192.168.1.1": false, "127.0.0.1": false,
		"169.254.169.254": false, "100.100.100.100": false, "0.0.0.0": false, "::1": false, "fd00::1": false, "fe80::1": false,
		"::ffff:127.0.0.1": false, "64:ff9b::7f00:1": false, "224.0.0.1": false} {
		if got := public(netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s: %v", ip, got)
		}
	}
}

func eventually(t *testing.T, done func() bool) {
	t.Helper()
	for range 100 {
		if done() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("it never happened")
}

func TestAgentOverMCP(t *testing.T) {
	r, _ := agentRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, &mcp.CommandTransport{Command: exec.Command(r.bin, "--home", r.agent, "mcp")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	use := func(name string, args map[string]any) string {
		args["machine"] = "box"
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	job := regexp.MustCompile(`[0-9a-f]{16}`).FindString(use("start_agent", map[string]any{"agent": "claude", "task": "do it"}))
	if out := use("wait_for_job", map[string]any{"job": job}); !strings.HasPrefix(out, "ended, exit code: 3; next position: ") || !strings.Contains(out, "words of the model") {
		t.Fatal(out)
	}
	job = regexp.MustCompile(`[0-9a-f]{16}`).FindString(use("start_agent", map[string]any{"agent": "claude", "task": "slowly"}))
	begin := time.Now()
	if out := use("wait_for_job", map[string]any{"job": job, "seconds": 2}); !strings.HasPrefix(out, "still running; next position: ") || time.Since(begin) > 10*time.Second {
		t.Fatal(out)
	}
	if out := use("list_jobs", map[string]any{}); !strings.Contains(out, "running") {
		t.Fatal("to stop waiting must not stop the job: " + out)
	}
	if out := use("wait_for_job", map[string]any{"job": "0000000000000000"}); !strings.Contains(out, "no session") {
		t.Fatal(out)
	}
}

func TestReviewFindings(t *testing.T) {
	r, _ := agentRig(t)
	peers := func() string { return strings.Fields(r.ok(r.target, "peers"))[0] }
	id := peers()

	// A folder can't draw on the screen on which the owner approves.
	r.ok(r.target, "mode", "host")
	r.ok(r.agent, "run", "box", "mkdir \"$(printf 'x\\033[2Jfake')\"")
	r.fails("needs approval", r.agent, "run", "--host", "--dir", "x\x1b[2Jfake", "box", "id")
	if out := r.ok(r.target, "approve"); strings.Contains(out, "\x1b") || !strings.Contains(out, `x\x1b[2Jfake"`) {
		t.Fatalf("%q", out)
	}
	// The same answer for a folder that is there and for one that is not.
	r.fails("there is no folder", r.agent, "run", "--dir", r.target, "box", "id")
	r.fails("there is no folder", r.agent, "run", "--dir", r.target+"x", "box", "id")

	// To take rights away means from everybody.
	r.ok(r.target, "network", "--for", id, "example.com")
	if out := r.ok(r.target, "network", "example.org"); !strings.Contains(out, "rights of its own") {
		t.Fatal(out)
	}
	r.ok(r.target, "network", "off")
	r.ok(r.target, "mode", "read-only")
	if out := r.ok(r.agent, "info", "box"); !strings.Contains(out, "mode: read-only, logins: claude") {
		t.Fatal(out)
	}
	r.ok(r.target, "mode", "sandbox")
	r.fails("read-only", r.agent, "run", "box", "id") // but to give them, not
	r.ok(r.target, "mode", "--for", id, "sandbox")
	r.ok(r.target, "logout", "claude")
	if out := r.ok(r.target, "peers"); strings.Contains(out, "claude ") || strings.Contains(out, "logins") {
		t.Fatal(out)
	}

	// Nothing gets away while the owner revokes.
	var starts sync.WaitGroup
	for range 6 {
		starts.Go(func() {
			for range 3 {
				exec.Command(r.bin, "--home", r.agent, "start", "box", "sleep 47").Run()
			}
		})
	}
	time.Sleep(300 * time.Millisecond)
	r.ok(r.target, "revoke", id)
	starts.Wait()
	if out := r.ok(r.target, "running"); out != "" {
		t.Fatal(out)
	}
}

// The rights change again and again while commands start. None is refused for that.
func TestRightsDuringStart(t *testing.T) {
	r := paired(t)
	stop := make(chan struct{})
	var owner sync.WaitGroup
	owner.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond): // slower than one start
				r.change(func(s *State) { s.Limits.Sessions = 20 + i%2 })
			}
		}
	})
	var starts sync.WaitGroup
	for range 4 {
		starts.Go(func() {
			for range 5 {
				if out, err := exec.Command(r.bin, "--home", r.agent, "run", "box", "echo hi").CombinedOutput(); err != nil || string(out) != "hi\n" {
					t.Errorf("%v %s", err, out)
				}
			}
		})
	}
	starts.Wait()
	close(stop)
	owner.Wait()
}

func TestProxyLimits(t *testing.T) {
	old := hopHome
	hopHome = t.TempDir()
	defer func() { hopHome = old }()
	p := &proxy{spec: &Spec{ID: "s", Who: "w"}, seen: map[string]bool{}, many: map[bool]int{}}
	for i := range 500 {
		p.note(fmt.Sprint("no", i), true, "refused")
	}
	p.note("no1", false, "allowed")
	p.note("no1", false, "allowed")
	b, _ := os.ReadFile(logPath())
	if n := strings.Count(string(b), "\n"); n != maxSeen+2 || strings.Count(string(b), "s no1\",\"outcome\":\"allowed") != 1 || strings.Count(string(b), "more hosts") != 1 {
		t.Fatalf("%d lines\n%s", n, b[max(0, len(b)-600):])
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	few := &fewConns{Listener: l, slots: make(chan struct{}, 1)}
	defer l.Close()
	came := make(chan net.Conn, 2)
	go func() {
		for {
			c, err := few.Accept()
			if err != nil {
				return
			}
			came <- c
		}
	}()
	for range 2 {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	first := <-came
	select {
	case <-came:
		t.Fatal("too many")
	case <-time.After(200 * time.Millisecond):
	}
	first.Close()
	first.Close()
	(<-came).Close()
}
