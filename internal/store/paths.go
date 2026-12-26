package store

import (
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
