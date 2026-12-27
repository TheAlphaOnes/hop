package agents

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWithServerKeepsTheRest(t *testing.T) {
	server := map[string]string{"command": "/bin/hop"}
	for in, want := range map[string]string{
		"": `{
  "mcpServers": {
    "hop": {
      "command": "/bin/hop"
    }
  }
}
`,
		`{"z":1,"mcpServers":{"other":{"b":2,"a":"é<"}},"a":1.50}`: `{
  "z": 1,
  "mcpServers": {
    "other": {
      "b": 2,
      "a": "é<"
    },
    "hop": {
      "command": "/bin/hop"
    }
  },
  "a": 1.50
}
`,
		`{"mcpServers":{"hop":{"command":"/old"}}}`: `{
  "mcpServers": {
    "hop": {
      "command": "/bin/hop"
    }
  }
}
`} {
		got, err := withServer([]byte(in), server)
		if err != nil || string(got) != want {
			t.Errorf("%s:\n%s\n%v", in, got, err)
		}
	}
}

func TestEditConfigLeavesWhatItCantRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	for _, text := range []string{"{ // mine\n}", `[1]`, `{"mcpServers":[]}`, `{} {}`, `{"a":1`} {
		os.WriteFile(path, []byte(text), 0o600)
		if err := editConfig(path, 1); err == nil {
			t.Error(text, "was changed")
		}
		if b, _ := os.ReadFile(path); string(b) != text {
			t.Errorf("%s became %s", text, b)
		}
	}
	// A link stays one.
	os.WriteFile(path, []byte("{}"), 0o644)
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	if err := editConfig(link, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 || !hasServer(path) {
		t.Fatal("the link was replaced")
	}
}
