//go:build linux || darwin

package e2e

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestAutostart uses the real home folder and the real launchd or systemd, so it
// only runs where nobody lives: on a test machine that is thrown away.
func TestAutostart(t *testing.T) {
	if os.Getenv("HOP_TEST_AUTOSTART") == "" {
		t.Skip("HOP_TEST_AUTOSTART is not set")
	}
	bin, err := buildOnce()
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	do := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	answers := func(want bool) {
		t.Helper()
		for range 100 {
			c, err := net.Dial("tcp", "127.0.0.1:4670")
			if err == nil {
				c.Close()
			}
			if (err == nil) == want {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("hop listens: want %v", want)
	}
	agent := t.TempDir()
	out := do(bin, "share", "--direct", "--address", "127.0.0.1", "--name", "box")
	t.Log(out[strings.Index(out, "hop listens"):])
	do(bin, "--home", agent, "add", regexp.MustCompile(`hop_[\w-]+`).FindString(out))

	// As when the power goes: hop can't tidy up.
	b, err := os.ReadFile(filepath.Join(home, ".hop", "serve.pid"))
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	fmt.Sscan(string(b), &pid)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	answers(false)

	if runtime.GOOS == "darwin" {
		plist := filepath.Join(home, "Library/LaunchAgents/io.github.thealphaones.hop.plist")
		do("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), plist)
	} else {
		do("systemctl", "--user", "daemon-reload")
		do("systemctl", "--user", "is-enabled", "hop")
		do("systemctl", "--user", "start", "hop")
	}
	answers(true)

	// It is the same machine as before, and jobs go on without it.
	alive := filepath.Join(home, "hop-workspace", "alive")
	do(bin, "--home", agent, "start", "box", "sleep 6; echo yes > alive")
	runs := filepath.Join(home, "hop-workspace", "runs")
	defer os.Remove(runs)
	id := strings.TrimSpace(do(bin, "--home", agent, "start", "--restart", "box", "echo x >> runs; sleep 60"))
	defer exec.Command(bin, "kill").Run()
	ran := func(times int) {
		t.Helper()
		for range 100 {
			if b, _ := os.ReadFile(runs); len(b) == 2*times {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("it did not run %d times", times)
	}
	ran(1)
	do(bin, "serve", "--stop")
	answers(false)
	for range 150 {
		if _, err := os.Stat(alive); err == nil {
			do("rm", alive)
			answers(false) // and nobody started it again
			// Jobs do not need hop serve for that: the system starts them itself.
			do("pkill", "-KILL", "-f", "keeper "+id)
			if runtime.GOOS == "darwin" {
				do("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), filepath.Join(home, "Library/LaunchAgents/io.github.thealphaones.hop.jobs.plist"))
			} else {
				do("systemctl", "--user", "daemon-reload")
				do("systemctl", "--user", "is-enabled", "hop-jobs")
				do("systemctl", "--user", "start", "hop-jobs")
			}
			ran(2)
			time.Sleep(time.Second)
			if err := exec.Command("pgrep", "-f", "hop.* keeper ").Run(); err != nil {
				t.Fatal("the job ended with what started it")
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the job ended with hop serve")
}
