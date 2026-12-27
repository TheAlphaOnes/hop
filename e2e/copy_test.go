//go:build linux || darwin

package e2e

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestCopy(t *testing.T) {
	r := paired(t)
	os.Mkdir(filepath.Join(r.ws, "data"), 0o755)
	here := filepath.Join(r.dir, "here")
	os.Mkdir(here, 0o755)
	for name, size := range map[string]int{"small one": 100, "empty": 0, "-large": 9 << 20} {
		data := make([]byte, size)
		rand.Read(data)
		local := filepath.Join(r.dir, name)
		os.WriteFile(local, data, 0o600)
		r.ok(r.agent, "copy", local, "box:data/")
		if there, err := os.ReadFile(filepath.Join(r.ws, "data", name)); err != nil || !bytes.Equal(there, data) {
			t.Fatalf("%s: %d of %d bytes arrived, %v", name, len(there), size, err)
		}
		r.ok(r.agent, "cp", "box:data/"+name, here)
		if back, err := os.ReadFile(filepath.Join(here, name)); err != nil || !bytes.Equal(back, data) {
			t.Fatalf("%s: %d of %d bytes came back, %v", name, len(back), size, err)
		}
	}
	os.WriteFile(filepath.Join(r.ws, "note"), []byte("look\n"), 0o600)
	r.ok(r.target, "mode", "read-only")
	if out := r.ok(r.agent, "copy", "box:note", "-"); out != "look\n" {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "files", "box"); out != "data/\nnote\n" {
		t.Fatal(out)
	}
	r.fails("read-only", r.agent, "copy", filepath.Join(r.dir, "small one"), "box:x")
	r.fails("one of the two", r.agent, "copy", "a", "b")
	r.fails("is a folder", r.agent, "copy", here, "box:")
	r.fails("", r.agent, "copy", "box:missing", filepath.Join(here, "missing"))
	left, _ := os.ReadDir(here)
	if len(left) != 3 {
		t.Fatal("a failed copy left something: ", left)
	}
}
