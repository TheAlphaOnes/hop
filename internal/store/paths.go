package store

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func Inside(parent, child string) bool {
	if runtime.GOOS == "darwin" { // its file system ignores the case
		parent, child = strings.ToLower(parent), strings.ToLower(child)
	}
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func RealPath(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// Lasting gives a path to this program that stays right after an update, for files
// that outlive this version of it. Homebrew has a folder for each version and removes
// the old one, but keeps a link to the newest.
func Lasting(exe string) string {
	real, err := RealPath(exe)
	if err != nil {
		return exe
	}
	prefix, rest, brewed := strings.Cut(real, cellar)
	if !brewed {
		return exe
	}
	_, inside, _ := strings.Cut(rest, "/")
	link := filepath.Join(prefix, "opt", "hop", inside)
	if to, err := RealPath(link); err != nil || to != real {
		return exe
	}
	return link
}

// Program is the path to this hop. There can be another one with that name in the PATH.
func Program() string {
	exe, err := os.Executable()
	if err != nil {
		return "hop"
	}
	return Lasting(exe)
}

const cellar = "/Cellar/hop/"

// Brewed says whether Homebrew installed the program at this path.
func Brewed(exe string) bool {
	real, err := RealPath(exe)
	return err == nil && strings.Contains(real, cellar)
}
