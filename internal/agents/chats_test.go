package agents

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	one   = "11111111-1111-4111-8111-111111111111"
	two   = "22222222-2222-4222-8222-222222222222"
	codex = "rollout-2026-12-28T00-46-50-01a2b8ef-26b0-7091-bc68-006a7dd9e811.jsonl"
)

// chatHome has a folder with a project, and chats that are only of this test.
func chatHome(t *testing.T) string {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude"))
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
	project := filepath.Join(dir, "my.app")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	return project
}

func put(t *testing.T, path, text string, age time.Duration) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	os.Chtimes(path, when, when)
}

func TestFindChat(t *testing.T) {
	project := chatHome(t)
	if _, err := FindChat("", "", project); err == nil {
		t.Fatal("found a chat where there is none")
	}
	put(t, filepath.Join(claudeProject(project), one+".jsonl"), "{}\n", 3*time.Hour)
	put(t, filepath.Join(claudeProject(project), "agent-a1.jsonl"), "{}\n", 0) // of a helper
	put(t, filepath.Join(claudeProject(project+"2"), two+".jsonl"), "{}\n", 0)
	day := filepath.Join(codexHome(), "sessions", "2026", "12", "28")
	meta := func(folder, source string) string {
		return `{"type":"session_meta","payload":{"cwd":"` + filepath.ToSlash(folder) + `","source":` + source + "}}\n"
	}
	other := "rollout-2026-12-28T09-00-00-33333333-3333-4333-8333-333333333333.jsonl"
	put(t, filepath.Join(day, other), meta(project, `{"subagent":"review"}`), 0)
	find := func(agent, id, want string) {
		t.Helper()
		if c, err := FindChat(agent, id, project); err != nil || c.Agent+" "+c.ID != want {
			t.Errorf("%q %q: %v %v", agent, id, c, err)
		}
	}
	find("", "", "claude "+one)
	find("", two, "claude "+two)
	if filepath.ToSlash(project) == project { // a path of Windows is no JSON as it is
		put(t, filepath.Join(day, codex), meta(project, `"cli"`), time.Hour)
		find("", "", "codex 01a2b8ef-26b0-7091-bc68-006a7dd9e811")
		find("claude", "", "claude "+one)
	}
	if _, err := FindChat("other", "", project); err == nil {
		t.Error("found a chat of an agent that hop does not know")
	}
}

func TestReadChatLeavesHalfALine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.jsonl")
	put(t, path, "{\"a\":1}\n{\"b\":", 0)
	if b, err := (Chat{Path: path}).Read(); err != nil || string(b) != "{\"a\":1}\n" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestSaveChat(t *testing.T) {
	project := chatHome(t)
	for _, name := range []string{"x.jsonl", "../" + one + ".jsonl", one, codex} {
		if _, err := SaveChat("claude", name, project, []byte("{}\n")); err == nil {
			t.Error("took the name", name)
		}
	}
	for _, text := range []string{"", "{}", "no\n", "{}\n{\n"} {
		if _, err := SaveChat("claude", one+".jsonl", project, []byte(text)); err == nil {
			t.Errorf("took %q", text)
		}
	}
	for _, text := range []string{"{}\n", "{}\n", "{}\n{\"a\":1}\n"} { // again, and longer
		c, err := SaveChat("claude", one+".jsonl", project, []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(c.Path); string(b) != text || filepath.Dir(c.Path) != claudeProject(project) {
			t.Fatalf("%s: %q", c.Path, b)
		}
	}
	if _, err := SaveChat("claude", one+".jsonl", project, []byte("{}\n{\"b\":1}\n")); err == nil {
		t.Error("a chat that went on here was lost")
	}
	c, err := SaveChat("codex", codex, project, []byte("{}\n"))
	if err != nil || c.Path != filepath.Join(codexHome(), "sessions", "2026", "12", "28", codex) {
		t.Fatal(c, err)
	}
	// The agent here ended in the middle of a line, which was not sent either.
	os.WriteFile(c.Path, []byte("{}\n{\"half"), 0o600)
	if _, err := SaveChat("codex", codex, project, []byte("{}\n{\"a\":1}\n")); err != nil {
		t.Error(err)
	}
}
