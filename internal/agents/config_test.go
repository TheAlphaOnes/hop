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
  "servers": {
    "hop": {
      "command": "/bin/hop"
    }
  }
}
`,
		`{
  "z": 1,
  "servers": {
    "other": {"b": 2, "a": "é<"}
  },
  "a": 1.50
}
`: `{
  "z": 1,
  "servers": {
    "other": {"b": 2, "a": "é<"},
    "hop": {
      "command": "/bin/hop"
    }
  },
  "a": 1.50
}
`,
		// Zed begins with such a file.
		`// Zed settings
{
  // big
  "size": 16,
  "theme": {
    "dark": "One Dark", // mine
  }, // the last
}
`: `// Zed settings
{
  // big
  "size": 16,
  "theme": {
    "dark": "One Dark", // mine
  }, // the last
  "servers": {
    "hop": {
      "command": "/bin/hop"
    }
  },
}
`,
		`{
  "a": 1 // no comma
}
`: `{
  "a": 1, // no comma
  "servers": {
    "hop": {
      "command": "/bin/hop"
    }
  }
}
`,
		`{"servers":{"hop":{"command":"/old"}}}`: `{"servers":{"hop":{
      "command": "/bin/hop"
    }}}`,
	} {
		got, err := withServer([]byte(in), "servers", server)
		if err != nil || string(got) != want {
			t.Errorf("%s:\n%s\n%v", in, got, err)
		}
		if again, err := withServer(got, "servers", server); err != nil || string(again) != string(got) {
			t.Errorf("the second time:\n%s\n%v", again, err)
		}
	}
}

func TestEditConfigLeavesWhatItCantRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	for _, text := range []string{`[1]`, `{"servers":[]}`, `{} {}`, `{"a":1`} {
		os.WriteFile(path, []byte(text), 0o600)
		if err := editConfig(path, "servers", 1); err == nil {
			t.Error(text, "was changed")
		}
		if b, _ := os.ReadFile(path); string(b) != text {
			t.Errorf("%s became %s", text, b)
		}
	}
	// A link stays one.
	os.WriteFile(path, []byte("{ // mine\n}"), 0o644)
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	if hasServer(link, "servers") {
		t.Fatal("it is not there yet")
	}
	if err := editConfig(link, "servers", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 || !hasServer(path, "servers") {
		t.Fatal("the link was replaced")
	}
}
