//go:build linux || darwin

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// The agent of these tests does what its task says, as a shell command.
const obedientClaude = "#!/bin/sh\nfor task; do :; done\neval \"$task\"\n"

// personEnv is a computer on which git knows no name, and no git-remote-hop.
func (r *rig) personEnv() []string {
	git, err := exec.LookPath("git")
	if err != nil {
		r.t.Skip("no git")
	}
	home := filepath.Join(r.dir, "person")
	os.MkdirAll(home, 0o755)
	return append(os.Environ(), "HOME="+home, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		// Else git tidies up in the background, also while the test removes the folder.
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false",
		"PATH="+filepath.Dir(git)+":/usr/bin:/bin")
}

// at runs hop in a folder of the computer of the agent.
func (r *rig) at(folder string, args ...string) (stdout, stderr string, err error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.bin, append([]string{"--home", r.agent}, args...)...)
	cmd.Dir, cmd.Env = folder, r.personEnv()
	var out, complaints strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &complaints
	err = cmd.Run()
	return out.String(), complaints.String(), err
}

func (r *rig) okAt(folder string, args ...string) (stdout, stderr string) {
	r.t.Helper()
	stdout, stderr, err := r.at(folder, args...)
	if err != nil {
		r.t.Fatalf("hop %v: %v\n%s%s", args, err, stdout, stderr)
	}
	return stdout, stderr
}

func (r *rig) failsAt(want, folder string, args ...string) {
	r.t.Helper()
	stdout, stderr, err := r.at(folder, args...)
	if err == nil || !strings.Contains(stderr, want) {
		r.t.Fatalf("hop %v: want failure with %q, got %v\n%s%s", args, want, err, stdout, stderr)
	}
}

func (r *rig) git(folder string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", folder, "-c", "user.name=a", "-c", "user.email=a@b"}, args...)...)
	cmd.Env = r.personEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// files writes each path with its text, and removes it when the text is empty.
func (r *rig) files(folder string, all map[string]string) {
	r.t.Helper()
	for name, text := range all {
		p := filepath.Join(folder, name)
		if text == "" {
			if err := os.Remove(p); err != nil {
				r.t.Fatal(err)
			}
			continue
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
}

// repository makes one with a commit of these files.
func (r *rig) repository(name string, all map[string]string) string {
	r.t.Helper()
	top := filepath.Join(r.dir, "code", name)
	os.MkdirAll(top, 0o755)
	r.git(top, "init", "-q", "-b", "main")
	r.files(top, all)
	r.git(top, "add", "-A")
	r.git(top, "commit", "-q", "--allow-empty", "-m", "first")
	return top
}

// state is all of a repository that hop must leave as it is.
func (r *rig) state(top string) string {
	r.t.Helper()
	status := r.git(top, "status", "--porcelain")
	index, err := os.ReadFile(filepath.Join(top, ".git", "index"))
	if err != nil {
		r.t.Fatal(err)
	}
	return status + string(index) + r.git(top, "rev-parse", "HEAD") + r.git(top, "branch", "-a") + r.git(top, "stash", "list")
}

func TestHere(t *testing.T) {
	r := paired(t)
	top := r.repository("my app", map[string]string{".gitignore": "node_modules/\n.env\n", "kept": "old\n", "staged": "old\n", "gone": "old\n",
		"stashed": "old\n", "sub/inside": "inside\n"})
	r.files(top, map[string]string{"stashed": "for later\n"})
	r.git(top, "stash", "-q")
	r.files(top, map[string]string{"kept": "changed\n", "staged": "staged\n", "gone": "", "new": "untracked\n", ".env": "secret\n", "run.sh": "#!/bin/sh\necho ran\n"})
	r.git(top, "add", "staged")
	os.Chmod(filepath.Join(top, "run.sh"), 0o755)
	os.Symlink("kept", filepath.Join(top, "link"))

	before := r.state(top)
	out, said := r.okAt(top, "run", "--here", "box", "cat kept staged new && ./run.sh && readlink link && ls -A && mkdir node_modules && echo warm > node_modules/x && basename \"$PWD\"")
	if !regexp.MustCompile(`^changed\nstaged\nuntracked\nran\nkept\n\.git\n\.gitignore\nkept\nlink\nnew\nrun\.sh\nstaged\nstashed\nsub\nmy-app-[0-9a-f]{8}\n$`).MatchString(out) {
		t.Fatalf("%q", out)
	}
	if said != "hop: took my app along, with 6 changed files that are not committed\n" {
		t.Fatalf("%q", said)
	}
	if jobs := r.ok(r.agent, "jobs", "--json"); strings.Count(jobs, `"id"`) != 1 { // not the steps of hop
		t.Fatal(jobs)
	}
	if after := r.state(top); after != before {
		t.Fatalf("the repository here changed:\n%q\n%q", before, after)
	}

	// The same folder again, with what changed since.
	r.files(top, map[string]string{"kept": "again\n", "new": ""})
	out, _ = r.okAt(top, "run", "--here", "box", "cat kept node_modules/x && ls new 2>/dev/null || echo no new")
	if out != "again\nwarm\nno new\n" {
		t.Fatalf("%q", out)
	}
	out, _ = r.okAt(filepath.Join(top, "sub"), "run", "--here", "box", "cat inside ../kept && basename \"$PWD\"")
	if out != "inside\nagain\nsub\n" {
		t.Fatalf("%q", out)
	}
	out, _ = r.okAt(top, "exec", "--here", "box", "--", "cat", "kept")
	if out != "again\n" {
		t.Fatalf("%q", out)
	}
	out, _ = r.okAt(top, "start", "--here", "box", "cat kept")
	if !regexp.MustCompile(`^[0-9a-f]{16}\n$`).MatchString(out) {
		t.Fatalf("%q", out)
	}
	job := strings.TrimSpace(out)
	r.failsAt("no branch of its own", top, "fetch", "box", job)
	r.failsAt("there is no job", top, "fetch", "box", "0000000000000000")

	// A linked worktree, in the middle of a merge that has a conflict.
	tree := filepath.Join(r.dir, "code", "linked tree")
	r.git(top, "worktree", "add", "-q", "-b", "side", tree)
	r.files(tree, map[string]string{"kept": "side\n"})
	r.git(tree, "commit", "-q", "-a", "-m", "side")
	r.git(top, "commit", "-q", "-a", "-m", "main")
	merge := exec.Command("git", "-C", tree, "-c", "user.name=a", "-c", "user.email=a@b", "merge", "main")
	merge.Env = r.personEnv()
	if merge.Run() == nil {
		t.Fatal("the merge had no conflict")
	}
	status := r.git(tree, "status", "--porcelain")
	if out, _ = r.okAt(tree, "run", "--here", "box", "grep -c '^<<<<<<<' kept"); out != "1\n" || r.git(tree, "status", "--porcelain") != status {
		t.Fatalf("%q", out)
	}

	// Before the first commit, and another project with the same name.
	fresh := filepath.Join(r.dir, "other", "my app")
	os.MkdirAll(fresh, 0o755)
	r.git(fresh, "init", "-q")
	r.files(fresh, map[string]string{"only": "one\n"})
	out, said = r.okAt(fresh, "run", "--here", "box", "cat only && pwd")
	first, _ := r.okAt(top, "run", "--here", "box", "pwd")
	if !strings.HasPrefix(out, "one\n") || strings.HasSuffix(out, first) || !strings.Contains(said, "with 1 file that is not committed") {
		t.Fatalf("%q %q %q", out, first, said)
	}

	// Several machines get it at the same time.
	r.ok(r.agent, "add", "--name", "two", r.share())
	out, _ = r.okAt(fresh, "run", "--here", "box,two", "cat only")
	if !strings.Contains(out, "box | one\n") || !strings.Contains(out, "two | one\n") {
		t.Fatalf("%q", out)
	}

	// A folder that somebody turned into a link leads nowhere.
	r.ok(r.agent, "run", "box", "mkdir victim && git init -q victim && echo mine > victim/precious && cd here && d=$(echo my-app-*"+first[len(first)-9:len(first)-1]+") && rm -rf \"$d\" && ln -s ../victim \"$d\"")
	r.failsAt("is not a folder that hop made", top, "run", "--here", "box", "true")
	if out := r.ok(r.agent, "run", "box", "cat victim/precious && ls victim"); out != "mine\nprecious\n" {
		t.Fatalf("%q", out)
	}

	plain := filepath.Join(r.dir, "plain")
	os.Mkdir(plain, 0o755)
	r.failsAt("run `git init` there first", plain, "run", "--here", "box", "true")
	r.failsAt("--here and --dir don't go together", top, "run", "--here", "--dir", "x", "box", "true")
	r.failsAt("--here and --host don't go together", top, "run", "--here", "--host", "box", "true")
	r.failsAt("--here and --continue don't go together", top, "agent", "--here", "--continue", job, "box", "claude", "x")
}

func TestHereAgent(t *testing.T) {
	r, _ := agentRig(t)
	r.files(filepath.Join(r.dir, "agents"), map[string]string{"claude": obedientClaude})
	lines := "1\n2\n3\n4\n5\n6\n7\n8\n9\n"
	top := r.repository("app", map[string]string{"a": lines, "b": "b\n", "sub/c": "c\n"})
	r.files(top, map[string]string{"a": "mine\n" + lines, "new": "untracked\n"})
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(top, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	jobID := regexp.MustCompile(`job ([0-9a-f]{16})`)
	ended := func(job string) {
		t.Helper()
		eventually(t, func() bool { return strings.Contains(r.ok(r.agent, "jobs", "box"), job+"  ended") })
	}

	before := r.state(top)
	out, said := r.okAt(top, "agent", "--here", "box", "claude", "cat new && echo agent >> a")
	job := jobID.FindStringSubmatch(said)[1]
	branch := proto.BranchOf(job)
	for _, want := range []string{"took app along, with 2 changed files", "on the branch " + branch, "git diff ", "hop fetch --apply box " + job} {
		if !strings.Contains(said, want) {
			t.Fatalf("no %q in\n%s", want, said)
		}
	}
	if out != "untracked\n" || read("a") != "mine\n"+lines {
		t.Fatalf("%q %q", out, read("a"))
	}
	if after := r.state(top); strings.Replace(after, "  "+branch+"\n", "", 1) != before {
		t.Fatalf("more than the branch changed:\n%q\n%q", before, after)
	}

	// Only what the agent did comes into the files, beside what is mine.
	head := r.git(top, "rev-parse", "HEAD")
	r.files(top, map[string]string{"b": "edited since\n"})
	out, _ = r.okAt(top, "fetch", "--apply", "box", job)
	if !strings.Contains(out, "nothing is committed") || read("a") != "mine\n"+lines+"agent\n" || read("b") != "edited since\n" || read("new") != "untracked\n" {
		t.Fatalf("%q %q %q", out, read("a"), read("b"))
	}
	if staged := r.git(top, "diff", "--cached", "--name-only"); staged != "" || r.git(top, "rev-parse", "HEAD") != head {
		t.Fatalf("staged %q", staged)
	}

	// All or nothing.
	out, said = r.okAt(top, "agent", "--here", "-d", "box", "claude", "echo theirs > b && echo theirs > d")
	job = strings.TrimSpace(out)
	if !strings.Contains(said, "hop fetch box "+job) || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(job) {
		t.Fatalf("%q %q", out, said)
	}
	ended(job)
	r.files(top, map[string]string{"b": "my own\n"})
	before = r.state(top)
	r.failsAt("so nothing was changed; merge the branch "+proto.BranchOf(job)+" by hand", top, "fetch", "--apply", "box", job)
	if _, err := os.Stat(filepath.Join(top, "d")); err == nil || read("b") != "my own\n" {
		t.Fatal("a part was applied")
	}
	if after := r.state(top); strings.Replace(after, "  "+proto.BranchOf(job)+"\n", "", 1) != before {
		t.Fatalf("%q\n%q", before, after)
	}

	// Two right after each other each get what was there.
	r.files(top, map[string]string{"b": "one\n"})
	out, _ = r.okAt(top, "agent", "--here", "-d", "box", "claude", "cp b got")
	one := strings.TrimSpace(out)
	r.files(top, map[string]string{"b": "two\n"})
	out, _ = r.okAt(top, "agent", "--here", "-d", "box", "claude", "cp b got")
	two := strings.TrimSpace(out)
	for job, want := range map[string]string{one: "one\n", two: "two\n"} {
		ended(job)
		r.okAt(top, "fetch", "box", job)
		if got := r.git(top, "show", proto.BranchOf(job)+":got"); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}

	// From a folder inside, and on with the same talk.
	sub := filepath.Join(top, "sub")
	_, said = r.okAt(sub, "agent", "--here", "box", "claude", "cat c > first")
	job = jobID.FindStringSubmatch(said)[1]
	r.okAt(sub, "fetch", "--apply", "box", job)
	_, said, err := r.at(sub, "agent", "--continue", job, "box", "claude", "echo more > second")
	if err != nil {
		t.Fatal(err, said)
	}
	next := jobID.FindStringSubmatch(said)[1]
	ended(next)
	r.okAt(sub, "fetch", "box", next)
	if got := r.git(top, "show", proto.BranchOf(job)+":sub/first", proto.BranchOf(job)+":sub/second"); got != "c\nmore\n" {
		t.Fatalf("%q", got)
	}
	// Only what is new comes on top of what was applied before.
	out, _ = r.okAt(sub, "fetch", "--apply", "box", next)
	if strings.Contains(out, "first") || read("sub/first") != "c\n" || read("sub/second") != "more\n" {
		t.Fatalf("%q", out)
	}
	// Also when the folder that it worked in is not there any more.
	r.files(top, map[string]string{"sub/c": ""})
	os.RemoveAll(sub)
	r.okAt(top, "run", "--here", "box", "true")
	r.okAt(top, "fetch", "box", job)
	out, _ = r.okAt(top, "fetch", "--apply", "box", one)
	if !strings.Contains(out, "nothing is committed") || read("got") != "one\n" {
		t.Fatalf("%q", out)
	}

	// git says no to a branch that is checked out.
	r.git(top, "switch", "-q", "-f", proto.BranchOf(two))
	r.failsAt("could not fetch "+proto.BranchOf(two), top, "fetch", "box", two)
	r.git(top, "switch", "-q", "-f", "main")

	// One that still works, and has done nothing yet.
	out, _ = r.okAt(top, "agent", "--here", "-d", "box", "claude", "sleep 30")
	job = strings.TrimSpace(out)
	out, _ = r.okAt(top, "fetch", "--apply", "box", job)
	if !strings.Contains(out, "still works") || !strings.Contains(out, "changed nothing") {
		t.Fatalf("%q", out)
	}
	r.ok(r.agent, "stop", "box", job)

	os.Mkdir(filepath.Join(top, "empty"), 0o755)
	r.failsAt("an agent can't start here", filepath.Join(top, "empty"), "agent", "--here", "box", "claude", "x")

	// A job that did not take the project along, into a repository that fits.
	r.okAt(top, "run", "--here", "box", "true")
	dir, _ := r.okAt(top, "run", "--here", "box", "pwd")
	folder := "here/" + filepath.Base(strings.TrimSpace(dir))
	out, _ = r.okAt(top, "agent", "-d", "--branch", "--dir", folder, "box", "claude", "echo far > far")
	job = strings.TrimSpace(out)
	ended(job)
	out, _ = r.okAt(top, "fetch", "box", job)
	if !strings.Contains(out, "far |") {
		t.Fatalf("%q", out)
	}
}

func TestHereOverMCP(t *testing.T) {
	r, _ := agentRig(t)
	r.files(filepath.Join(r.dir, "agents"), map[string]string{"claude": obedientClaude})
	top := r.repository("app", map[string]string{"a": "old\n"})
	r.files(top, map[string]string{"a": "new\n"})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.Command(r.bin, "--home", r.agent, "mcp")
	cmd.Env = r.personEnv()
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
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
	if out := use("run_command", map[string]any{"command": "cat a", "local_folder": top}); !slices.Equal(strings.Split(out, "\n")[:1], []string{"took app along, with 1 changed file that is not committed"}) || !strings.HasSuffix(out, "new\n") {
		t.Fatalf("%q", out)
	}
	for _, other := range []map[string]any{{"folder": "x"}, {"outside_sandbox": true}} {
		other["command"], other["local_folder"] = "true", top
		if out := use("run_command", other); !strings.Contains(out, "can't be used with") {
			t.Fatalf("%q", out)
		}
	}
	id := regexp.MustCompile(`job ([0-9a-f]{16})`)
	out := use("start_job", map[string]any{"command": "cat a", "local_folder": top})
	if job := id.FindStringSubmatch(out)[1]; !strings.Contains(use("wait_for_job", map[string]any{"job": job}), "new\n") {
		t.Fatal(out)
	}
	out = use("start_agent", map[string]any{"agent": "claude", "task": "echo agent >> a", "local_folder": top})
	job := id.FindStringSubmatch(out)[1]
	if !strings.Contains(out, "fetch_work") {
		t.Fatal(out)
	}
	use("wait_for_job", map[string]any{"job": job})
	out = use("fetch_work", map[string]any{"job": job, "local_folder": top, "apply": true})
	if b, _ := os.ReadFile(filepath.Join(top, "a")); string(b) != "new\nagent\n" || !strings.Contains(out, "nothing is committed") {
		t.Fatalf("%q %q", out, b)
	}
}

// The menu asks once whether the project here goes along.
func TestHereByQuestion(t *testing.T) {
	if exec.Command("python3", "-c", "import os; os.waitstatus_to_exitcode").Run() != nil {
		t.Skip("no python3 that can make a terminal")
	}
	r := paired(t)
	top := r.repository("app", map[string]string{"a": "from here\n"})
	cmd := r.terminal(r.agent,
		" $ ", "cat a\r",
		"Take app along, with what is not committed? [Y/n] ", "y\r",
		"took app along", "",
		"\nfrom here\n", "",
		" $ ", ":back\r")
	cmd.Args[4] += "|shell|box" // what hop gets
	cmd.Dir = top
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// In a pipe, the next line is a command and no answer.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	piped := exec.CommandContext(ctx, r.bin, "--home", r.agent, "shell", "box")
	piped.Dir, piped.Stdin = top, strings.NewReader("echo one\necho two\n")
	if out, err := piped.CombinedOutput(); err != nil || !strings.Contains(string(out), "one\n") || !strings.Contains(string(out), "two\n") || strings.Contains(string(out), "Take app") {
		t.Fatalf("%v\n%s", err, out)
	}
}
