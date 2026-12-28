//go:build linux || darwin

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/sandbox"
)

// It plays both agents: it reads the chat that it goes on with, and writes on in
// the file in which the real ones do.
const talkingAgent = `#!/bin/sh
echo "args: $*"
name=$(basename "$0") from= id= last=
for a; do
  case $last in --resume) from=$a;; --session-id) id=$a;; resume) id=$a;; esac
  last=$a
done
if [ $name = claude ]; then
  mkdir -p "$HOME/.claude/projects/p"
  [ -f "$from" ] || from=$HOME/.claude/projects/p/$from.jsonl
  [ -n "$id" ] || id=$(basename "$from" .jsonl)
  chat=$HOME/.claude/projects/p/$id.jsonl
  [ "$from" = "$chat" ] || cat "$from" > "$chat"
else
  chat=$(ls "$HOME"/.codex/sessions/*/*/*/rollout-*"$id".jsonl)
fi
echo "knows: $(cat "$chat" | tr '\n' ' ')"
echo '{"more":"from the machine"}' >> "$chat"
cat draft.txt
echo done >> draft.txt
`

func TestMove(t *testing.T) {
	r, _ := agentRig(t)
	bin := filepath.Join(r.dir, "agents")
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(talkingAgent), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	login := exec.Command(r.bin, "--home", r.target, "login", "codex", "--url", "http://127.0.0.1:1")
	login.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	login.Stdin = strings.NewReader("REALKEY\n")
	if out, err := login.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	// A project with a chat of each agent, on the computer here.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(home, "app")
	os.Mkdir(project, 0o755)
	here := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = project
		cmd.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+home+"/claude", "CODEX_HOME="+home+"/codex", "HOP_HOME="+r.agent)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	hop := func(args ...string) string {
		t.Helper()
		return here(append([]string{r.bin, "--home", r.agent}, args...)...)
	}
	here("git", "init", "-q", "-b", "main")
	here("git", "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "--allow-empty", "-m", "first")
	os.WriteFile(filepath.Join(project, "draft.txt"), []byte("not committed\n"), 0o644)
	const claudeID, codexID = "11111111-1111-4111-8111-111111111111", "01a2b8ef-26b0-7091-bc68-006a7dd9e811"
	chats := map[string]string{
		"claude": filepath.Join(home, "claude", "projects", regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(project, "-"), claudeID+".jsonl"),
		"codex":  filepath.Join(home, "codex", "sessions", "2026", "12", "28", "rollout-2026-12-28T00-46-50-"+codexID+".jsonl"),
	}
	const talk = `{"type":"session_meta","payload":{"cwd":"%"}}` + "\n" + `{"said":"BANANA"}` + "\n"
	for _, path := range chats {
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(talk, "%", project)+`{"half`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, agent := range []string{"claude", "codex"} {
		if sandbox.HasProgram(agent, nil, false) {
			t.Logf("this computer has a real %s, which the machine finds first", agent)
			continue
		}
		out := hop("move", "--agent", agent, "box", "finish it")
		job := regexp.MustCompile(`(?m)^[0-9a-f]{16,}$`).FindString(out)
		log := hop("logs", "-f", "box", job)
		for _, want := range []string{"BANANA", "not committed", "hop moved this conversation", "finish it"} {
			if !strings.Contains(log, want) {
				t.Fatalf("%s: no %q in\n%s\n%s", agent, want, out, log)
			}
		}
		if strings.Contains(log, "half") {
			t.Fatal(log)
		}
		if jobs := hop("jobs", "box"); !strings.Contains(jobs, agent+`: "finish it"`) {
			t.Fatal(jobs)
		}
		// It can go on there, and still knows all of it.
		if out := hop("agent", "--continue", job, "box", agent, "more"); !strings.Contains(out, "BANANA") || !strings.Contains(out, "from the machine") {
			t.Fatal(out)
		}
		if out := r.ok(r.agent, "run", "box", "ls .hop-chats"); out != "" {
			t.Fatalf("a copy of the chat stayed: %s", out)
		}

		out = hop("fetch", "--apply", "--chat", "box", job)
		id := regexp.MustCompile(agent + ` (?:--)?resume (\S+)`).FindStringSubmatch(out)
		if id == nil {
			t.Fatal(out)
		}
		back := filepath.Join(filepath.Dir(chats[agent]), id[1]+".jsonl")
		if agent == "codex" {
			back = chats[agent]
		}
		b, err := os.ReadFile(back)
		if agent == "claude" { // a chat of its own, and the first one is as it was
			if err != nil || strings.Count(string(b), "from the machine") != 2 || id[1] == claudeID {
				t.Fatalf("%v %s\n%s", err, out, b)
			}
			if b, _ := os.ReadFile(chats[agent]); strings.Contains(string(b), "machine") {
				t.Fatalf("the chat here changed: %s", b)
			}
		} else if err != nil || strings.Count(string(b), "from the machine") != 2 {
			t.Fatalf("%v %s\n%s", err, out, b)
		}
		os.WriteFile(filepath.Join(project, "draft.txt"), []byte("not committed\n"), 0o644)
	}
}
