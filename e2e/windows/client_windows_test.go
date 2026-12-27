// Package windows tests hop.exe against a machine that runs already, in WSL.
// scripts/test-windows.ps1 makes that machine and starts these tests.
package windows

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type computer struct {
	t              *testing.T
	bin, home, dir string
}

func (c computer) command(args ...string) *exec.Cmd {
	return exec.Command(c.bin, append([]string{"--home", c.home}, args...)...)
}

func (c computer) ok(args ...string) string {
	c.t.Helper()
	out, err := c.command(args...).CombinedOutput()
	if err != nil {
		c.t.Fatalf("hop %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestClient(t *testing.T) {
	for _, via := range []string{"DIRECT", "SSH"} {
		t.Run(via, func(t *testing.T) {
			code := os.Getenv("HOP_TEST_CODE_" + via)
			if code == "" {
				t.Fatal("start this with scripts/test-windows.ps1")
			}
			dir := filepath.Join(t.TempDir(), "with space")
			c := computer{t, filepath.Join(dir, "hop.exe"), filepath.Join(dir, "my home"), dir}
			build := exec.Command("go", "build", "-o", c.bin, ".")
			build.Dir = "../.."
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("%s", out)
			}
			c.ok("add", code)
			testMachine(t, c)
		})
	}
}

func testMachine(t *testing.T, c computer) {
	t.Run("run", func(t *testing.T) {
		if out := c.ok("run", "box", "echo hi; uname -s"); out != "hi\nLinux\n" {
			t.Fatalf("%q", out)
		}
		out, err := c.command("run", "box", "echo oops >&2; exit 7").CombinedOutput()
		if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 7 || string(out) != "oops\n" {
			t.Fatalf("%v %q", err, out)
		}
	})
	t.Run("bytes stay as they are", func(t *testing.T) {
		data := make([]byte, 3<<20)
		rand.Read(data)
		copy(data, "\r\n\x1a\n\r") // Windows likes to change these
		cmd := c.command("exec", "box", "--", "cat")
		cmd.Stdin = bytes.NewReader(data)
		out, err := cmd.Output()
		if err != nil || !bytes.Equal(out, data) {
			t.Fatalf("%v, %d of %d bytes", err, len(out), len(data))
		}
	})
	t.Run("jobs", func(t *testing.T) {
		id := strings.TrimSpace(c.ok("start", "box", "echo first; sleep 2; echo last"))
		if out := c.ok("logs", "-f", "box", id); out != "first\nlast\n" {
			t.Fatalf("%q", out)
		}
		long := strings.TrimSpace(c.ok("start", "box", "sleep 300"))
		c.ok("stop", "box", long)
		if out := c.ok("jobs", "box"); !strings.Contains(out, id) || !strings.Contains(out, long) {
			t.Fatal(out)
		}
	})
	t.Run("many at once", func(t *testing.T) {
		var all sync.WaitGroup
		for i := range 5 {
			all.Go(func() {
				want := fmt.Sprintf("%d\n", i)
				if out, err := c.command("run", "box", "echo "+want).CombinedOutput(); err != nil || string(out) != want {
					t.Errorf("%v %q", err, out)
				}
			})
		}
		// Each writes the same file.
		address, port := c.address()
		for range 5 {
			all.Go(func() {
				if out, err := c.command("address", "box", address+":"+port).CombinedOutput(); err != nil {
					t.Errorf("%v %s", err, out)
				}
			})
		}
		all.Wait()
	})
	t.Run("mcp", func(t *testing.T) {
		cmd := c.command("mcp")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
		time.Sleep(time.Second)
		in.Close()
		cmd.Wait()
		if !strings.Contains(out.String(), `"serverInfo"`) {
			t.Fatal(out.String())
		}
	})
	t.Run("git", func(t *testing.T) {
		folder := strings.ToLower(strings.ReplaceAll(filepath.Base(filepath.Dir(c.dir)), " ", "")) + strings.ReplaceAll(t.Name(), "/", "-")
		repo := filepath.Join(c.dir, "my repo")
		os.Mkdir(repo, 0o700)
		env := append(os.Environ(), "PATH="+c.dir+";"+os.Getenv("PATH"), "HOP_HOME="+c.home,
			"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
		do := func(name string, args ...string) string {
			t.Helper()
			cmd := exec.Command(name, args...)
			cmd.Dir, cmd.Env = repo, env
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s %v: %v\n%s", name, args, err, out)
			}
			return string(out)
		}
		for range 2 { // the second time after an update of hop
			cmd := exec.Command(c.bin, "git")
			cmd.Env = env
			// Go looks for programs with its own PATH, and so does hop.
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
		do("git", "init", "-q", "-b", "main")
		os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one"), 0o600)
		do("git", "add", ".")
		do("git", "commit", "-qm", "one")
		do("git", "push", "-q", "hop://box/"+folder, "main")
		c.ok("run", "--dir", folder, "box", "git checkout -q -b agent && echo two > a.txt && git -c user.name=b -c user.email=b@example.com commit -qam two")
		do("git", "fetch", "-q", "hop://box/"+folder, "agent:agent")
		if out := do("git", "show", "agent:a.txt"); out != "two\n" {
			t.Fatalf("%q", out)
		}
	})
	t.Run("what can't work says so", func(t *testing.T) {
		if out, err := c.command("share", "--direct").CombinedOutput(); err == nil || !strings.Contains(string(out), "WSL") {
			t.Fatalf("%v %s", err, out)
		}
		address, port := c.address()
		out, err := c.command("address", "box", "127.0.0.1:1").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "doesn't answer there") {
			t.Fatalf("%v %s", err, out)
		}
		c.ok("address", "box", address+":"+port)
	})
	t.Run("remove", func(t *testing.T) {
		c.ok("remove", "box")
		if left, _ := filepath.Glob(filepath.Join(c.home, "keys", "*")); len(left) > 0 {
			t.Fatal(left)
		}
	})
}

// address is where the machine is, from "box  user@address:port", or with " +1"
// after it when it has another one.
func (c computer) address() (address, port string) {
	list, _, _ := strings.Cut(strings.TrimSpace(c.ok("list")), " +")
	address, port, _ = strings.Cut(list[strings.LastIndex(list, "@")+1:], ":")
	return address, port
}
