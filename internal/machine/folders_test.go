//go:build linux || darwin

package machine

import (
	"path/filepath"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/store"
)

func TestWorkspaceLimits(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	store.Home = filepath.Join(dir, "state")
	if err := checkShared(filepath.Join(dir, "work"), true); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"/", dir, filepath.Join(store.Home)} {
		if checkShared(bad, true) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
