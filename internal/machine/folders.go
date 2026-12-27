//go:build linux || darwin

package machine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// ProgramFolders finds what a program needs in order to start: the folder of
// its link, and that of the program itself or of its npm package.
func ProgramFolders(program string) ([]string, error) {
	link, err := exec.LookPath(program)
	if err != nil {
		return nil, fmt.Errorf("%s is not installed here", program)
	}
	if link, err = filepath.Abs(link); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(link)
	if err != nil {
		return nil, err
	}
	folders := []string{filepath.Dir(link)}
	if root, _, found := strings.Cut(real, "/lib/node_modules/"); found {
		folders = append(folders, root)
	} else if root, _, found := strings.Cut(real, "/versions/"); found {
		folders = append(folders, root+"/versions") // so that it still works after an update
	} else {
		folders = append(folders, filepath.Dir(real))
	}
	if st, err := os.Stat(browsersFolder()); err == nil && st.IsDir() && program == agents.Browser {
		folders = append(folders, browsersFolder())
	}
	var needed []string
	for _, f := range folders {
		r, err := store.RealPath(f)
		if err != nil {
			return nil, err
		}
		if err := checkShared(r, false); err != nil {
			return nil, err
		}
		there := slices.ContainsFunc([]string{"/usr", "/bin", "/sbin", "/opt"}, func(p string) bool { return store.Inside(p, r) })
		if !there && !slices.Contains(needed, r) {
			needed = append(needed, r)
		}
	}
	return needed, nil
}

// checkShared refuses a folder with which an agent could change hop itself,
// read keys, or plant something that the system starts later.
func checkShared(dir string, writable bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	at := func(p ...string) string { return filepath.Join(append([]string{home}, p...)...) }
	never := []string{store.Home, at(".ssh"), at(".gnupg"), at(".aws"), at(".config", "gh"), at("Library", "Keychains")}
	above := append([]string{home}, never...)
	if writable {
		above = append(above, exe)
		never = append(never, at("Library", "LaunchAgents"), at(".config"), at("bin"), at(".local", "bin"), at(".claude"), at(".codex"))
	}
	real := func(p string) string {
		if r, err := store.RealPath(p); err == nil {
			return r
		}
		return p
	}
	for _, p := range above {
		if r := real(p); store.Inside(dir, r) {
			return proto.NewProblem(proto.Forbidden, "%s can't be shared, because %s is inside it; choose a smaller folder", dir, r)
		}
	}
	for _, p := range never {
		if r := real(p); store.Inside(r, dir) {
			return proto.NewProblem(proto.Forbidden, "%s can't be shared, because it is inside %s", dir, r)
		}
	}
	return nil
}
