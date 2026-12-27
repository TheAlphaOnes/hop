//go:build linux || darwin

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShell(t *testing.T) {
	r := fullRig(t)
	os.MkdirAll(filepath.Join(r.ws, "my app's"), 0o755)
	cmd := exec.Command(r.bin, "--home", r.agent, "shell", "box")
	cmd.Stdin = strings.NewReader(strings.Join([]string{
		`cd "my app's"`, "pwd", "cd nowhere", "echo still; false || basename \"$PWD\"", "sh -c 'exit 7'", "cd .. && echo and more",
		":start echo job > made", "cd ..", "pwd", ":nonsense", ":back", "echo not this"}, "\n"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rest := string(out)
	for _, want := range []string{r.ws + "/my app's\n", "nowhere", "still\nmy app's\n", "(exit code 7)", "and more\n", "\n" + r.ws + "\n", ":start <command>"} {
		_, after, found := strings.Cut(rest, want)
		if !found {
			t.Fatalf("no %q in order in:\n%s", want, out)
		}
		rest = after
	}
	if strings.Contains(string(out), "not this") {
		t.Fatal(string(out))
	}
	r.waitFile("my app's/made")
	if out, err := exec.Command(r.bin, "--home", r.agent).CombinedOutput(); err != nil || !strings.Contains(string(out), "Get started") && !strings.Contains(string(out), "get started") {
		t.Fatalf("%v\n%s", err, out) // no questions without a terminal
	}
}
