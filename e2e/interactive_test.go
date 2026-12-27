//go:build linux || darwin

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// asTerminal runs hop in a terminal. For each pair it waits for a text, and then
// types the other one. {code} is the code that hop printed in a file. Each step has
// its own time: a busy computer can take long for one, such as the first start of a
// new program on a Mac, and that must not be missing at the end.
const asTerminal = `
import os, pty, re, select, sys, time
codes, args, steps = sys.argv[1], sys.argv[2].split("|"), sys.argv[3:]
pid, fd = pty.fork()
if pid == 0:
    os.execv(args[0], args)
seen = ""
def read():
    global seen
    if select.select([fd], [], [], 0.1)[0]:
        try:
            data = os.read(fd, 65536)
        except OSError:
            data = b""
        if not data:
            return False
        text = data.decode(errors="replace").replace("\r", "")
        seen += text
        sys.stdout.write(text)
        sys.stdout.flush()
        found = re.search(r"hop add (hop_[\w-]+)\s", seen)
        if found and args[-1] != "client":
            open(codes, "w").write(found.group(1))
    return True
for want, answer in zip(steps[::2], steps[1::2]):
    at, end = -1, time.time() + 40
    while (at := seen.find(want)) < 0:
        if not read() or time.time() > end:
            sys.exit("\nnever saw: " + want)
    seen = seen[at + len(want):]
    if "{code}" in answer:
        while not (os.path.exists(codes) and os.path.getsize(codes)):
            time.sleep(0.1)
            if time.time() > end:
                sys.exit("no code")
        answer = answer.replace("{code}", open(codes).read())
    if "{running}" in answer: # the command has to be there before it gets ctrl+c
        answer = answer.replace("{running}", "")
        time.sleep(2)
    if answer: # hop may have ended already
        os.write(fd, answer.encode())
end = time.time() + 40
while read():
    if time.time() > end:
        sys.exit("\nit did not end")
sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]))
`

func (r *rig) terminal(home string, steps ...string) *exec.Cmd {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	r.t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "python3", append([]string{"-c", asTerminal, filepath.Join(r.dir, "code"), r.bin + "|--home|" + home}, steps...)...)
	// Without the agents of whoever runs this test: hop would offer to change them.
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(r.dir, "agents")+":/usr/bin:/bin", "TERM=xterm", "HOME="+filepath.Join(r.dir, "person"))
	return cmd
}

// Two people, or one at two computers, who only know the word hop.
func TestBothSidesByQuestions(t *testing.T) {
	if exec.Command("python3", "-c", "import os; os.waitstatus_to_exitcode").Run() != nil {
		t.Skip("no python3 that can make a terminal")
	}
	r := newRigVia(t, true)
	os.Mkdir(filepath.Join(r.dir, "agents"), 0o755)
	os.WriteFile(filepath.Join(r.dir, "agents", "claude"), []byte("#!/bin/sh\n[ $2 = add ] && echo \"$@\" > '"+r.dir+"/added'\n"), 0o755)
	os.Mkdir(filepath.Join(r.dir, "person"), 0o755) // whose shared folder is not that of the real one
	r.ok(r.target, "config", "address", "127.0.0.1")

	type result struct {
		out string
		err error
	}
	server := make(chan result, 1)
	owner := r.terminal(r.target,
		"What is this computer?", "2\r",
		"What may agents do", "1\r",
		"How should the other computer get in?", "7\r",
		"Type a number from 1 to 2.", "1\r",
		"Name of this machine", "my box\r",
		"such as build-server", "box\r",
		"Address that the other computer can reach [127.0.0.1]", "\r",
		"You are done here", "")
	go func() { out, err := owner.CombinedOutput(); server <- result{string(out), err} }()

	client := r.terminal(r.agent,
		"What is this computer?", "\r",
		"Code or login: ", "nonsense\r",
		"a code begins with hop_", "hop add {code}\r",
		"Name for this machine [box]", "work\r",
		"Connected to work", "",
		"Let Claude Code use your machines?", "\r",
		"Claude Code has it", "",
		"1   work", "1\r",
		"work, ", "cd /\r",
		"work / $ ", "echo $((40+2))\r",
		"\n42\nwork / $ ", "sleep 29\r",
		"sleep 29\n", "{running}\x03",
		"(exit code ", "",
		"work / $ ", "half a li\x03",
		"work / $ ", "echo $((50+3))\r",
		"\n53\nwork / $ ", ":back\r",
		"> ", "quit\r")
	out, err := client.CombinedOutput()
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if s := <-server; s.err != nil {
		t.Fatalf("%v\n%s", s.err, s.out)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "added")); !strings.HasSuffix(string(b), "/hop mcp\n") {
		t.Fatalf("claude got %q", b)
	}

	if b, _ := os.ReadFile(filepath.Join(r.dir, "person", ".claude", "skills", "hop", "SKILL.md")); !strings.HasPrefix(string(b), "---\nname: hop\n") {
		t.Fatalf("claude got no skill: %q", b)
	}

	// The owner looks again, and takes the access away.
	if out, err := r.terminal(r.target,
		"1 with access, 0 running", "this\r",
		"full: everything", "1\r",
		"Leave it as it is", "5\r",
		"nobody", "back\r",
		"What is this computer?", "",
		"[1] > ", "\x04").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	r.fails("doesn't accept", r.agent, "info", "work")
}
