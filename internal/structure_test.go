package internal

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// layers has the parts of hop from top to bottom. One may only use those below.
var layers = []string{"cli", "api", "mcpserver", "client", "machine", "session", "sandbox", "agents", "direct", "procs", "audit", "notify", "keys", "proto", "store"}

func TestStructure(t *testing.T) {
	const own = "github.com/TheAlphaOnes/hop/internal/"
	files, err := filepath.Glob("*/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		from := filepath.Dir(file)
		level := slices.Index(layers, from)
		if level < 0 {
			t.Errorf("%s: put %q in the list of layers, and in docs/architecture.md", file, from)
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range f.Imports {
			path, _ := strconv.Unquote(i.Path.Value)
			to, ours := strings.CutPrefix(path, own)
			if !ours {
				continue
			}
			if slices.Index(layers, to) <= level {
				t.Errorf("%s uses %s, which is not below it", file, to)
			}
			agentSide := slices.Contains([]string{"api", "mcpserver", "client"}, from)
			if agentSide && slices.Contains([]string{"machine", "session", "sandbox"}, to) {
				t.Errorf("%s is on the side of the agent and uses %s, from the controlled side", file, to)
			}
		}
	}
}
