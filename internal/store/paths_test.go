package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLasting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no Homebrew on Windows")
	}
	prefix, err := RealPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	make := func(version string) string {
		exe := filepath.Join(prefix, "Cellar", "hop", version, "bin", "hop")
		if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		return exe
	}
	link := filepath.Join(prefix, "opt", "hop")
	os.Mkdir(filepath.Dir(link), 0o755)
	old := make("0.5.0")
	os.Symlink(filepath.Join(prefix, "Cellar", "hop", "0.5.0"), link)
	stays := filepath.Join(link, "bin", "hop")
	if got := Lasting(old); got != stays {
		t.Fatalf("%s, want %s", got, stays)
	}
	if !Brewed(stays) {
		t.Fatal("Homebrew is not seen")
	}

	// The link leads to another version, so it would start another program.
	if other := make("0.4.0"); Lasting(other) != other {
		t.Fatal(Lasting(other))
	}
	plain := filepath.Join(prefix, "hop")
	os.WriteFile(plain, nil, 0o755)
	if Lasting(plain) != plain || Brewed(plain) {
		t.Fatal(Lasting(plain))
	}
}
