//go:build linux || darwin

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// inviteSSH stands for the ssh of a user who can log in. Only what hop does with
// its own key goes to the real one. HOP_HOME keeps the real settings out of it.
const inviteSSH = `#!/bin/sh
case " $* " in
*" HostKeyAlias=hop-"*) exec /usr/bin/ssh -F none "$@" ;;
*" -G "*) printf 'user %s\nhostname 127.0.0.1\nport %s\n' "$(id -un)" PORT; exit ;;
esac
echo "Welcome to this server. hop_short is no code"
for last; do :; done
cd / && exec env HOME='DIR/person' HOP_HOME='DIR/target home' SSH_CONNECTION="1.1.1.1 9 1.1.1.1 PORT" PATH='DIR/there':/usr/bin:/bin sh -c "$last"
`

func TestInvite(t *testing.T) {
	r := newRigVia(t, false)
	r.share() // so that the machine knows its test files
	for _, d := range []string{"person", "there", "here"} {
		os.Mkdir(filepath.Join(r.dir, d), 0o755)
	}
	script := strings.NewReplacer("DIR", r.dir, "PORT", r.port).Replace(inviteSSH)
	os.WriteFile(filepath.Join(r.dir, "here", "ssh"), []byte(script), 0o755)
	os.Symlink(r.bin, filepath.Join(r.dir, "there", "hop"))
	hop := func(args ...string) (string, error) {
		cmd := exec.Command(r.bin, append([]string{"--home", r.agent}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(r.dir, "here")+":/usr/bin:/bin")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := hop("add", "--ssh", "--name", "web", "--mode", "full", "someone@127.0.0.1"); err != nil || !strings.Contains(out, "Connected to web") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := hop("run", "web", "cat '"+r.secret+"'"); err != nil || out != "TOPSECRET" {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, bad := range []string{"-oProxyCommand=x@y", "a@b;c", "a b@c"} {
		if out, err := hop("add", "--name", "bad", "--", bad); err == nil || strings.Contains(out, "Logging in") {
			t.Fatalf("%s: %s", bad, out)
		}
	}
	if out, err := hop("add", "--name", "web2", "--mode", "x;y", "someone@127.0.0.1"); err == nil || !strings.Contains(out, "there is no mode") {
		t.Fatal(out)
	}

	// Without --ssh, only the pairing needs it. "server" means something only to ssh.
	port := freePort(t)
	r.ok(r.target, "config", "listen", "127.0.0.1:"+port)
	t.Cleanup(func() { r.hop(r.target, "serve", "--stop") })
	if out, err := hop("add", "--name", "web3", "--mode", "full", "someone@server"); err != nil || !strings.Contains(out, "Connected to web3") {
		t.Fatalf("%v\n%s", err, out)
	}
	if list, err := hop("list", "--json"); err != nil || !strings.Contains(list, `"port": `+port) || !strings.Contains(list, `"via": "direct"`) {
		t.Fatalf("%v\n%s", err, list)
	}
	os.Remove(filepath.Join(r.dir, "here", "ssh"))
	if out, err := hop("run", "web3", "cat '"+r.secret+"'"); err != nil || out != "TOPSECRET" {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Requests after the first one use its connection, and rights still count at once.
func TestSharedConnection(t *testing.T) {
	r := newRigVia(t, false)
	short, err := os.MkdirTemp("/tmp", "hop") // the path of a socket has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	r.agent = short
	r.ok(r.agent, "add", r.share("--mode", "full"))
	logins := func() int {
		b, _ := os.ReadFile(filepath.Join(r.dir, "sshd.log"))
		return strings.Count(string(b), "Accepted publickey")
	}
	before := logins()
	began := time.Now()
	for i := range 15 { // more than an SSH server allows at once in one connection
		if out := r.ok(r.agent, "run", "box", fmt.Sprintf("echo %d; exit 0", i)); out != fmt.Sprintf("%d\n", i) {
			t.Fatal(out)
		}
	}
	t.Logf("%v for each", time.Since(began)/15)
	if n := logins() - before; n > 1 {
		t.Fatalf("%d logins", n)
	}
	done := make(chan error, 14)
	for range cap(done) {
		go func() {
			out, err := exec.Command(r.bin, "--home", r.agent, "run", "box", "sleep 1; echo hi").CombinedOutput()
			if err == nil && string(out) != "hi\n" {
				err = fmt.Errorf("%s", out)
			}
			done <- err
		}()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	// A dead one is not in the way.
	exec.Command("pkill", "-STOP", "-f", "ssh: "+short).Run()
	defer exec.Command("pkill", "-KILL", "-f", "ssh: "+short).Run()
	old := time.Now().Add(-time.Hour)
	marks, _ := filepath.Glob(filepath.Join(short, "ssh", "*.used"))
	if len(marks) != 1 {
		t.Fatal(marks)
	}
	os.Chtimes(marks[0], old, old)
	r.ok(r.agent, "run", "box", "true")

	id := strings.Fields(r.ok(r.target, "peers"))[0]
	r.ok(r.target, "revoke", id)
	r.fails("", r.agent, "run", "box", "true")
}
