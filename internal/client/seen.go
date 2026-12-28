package client

import (
	"os"
	"path/filepath"
	"time"

	"github.com/TheAlphaOnes/hop/internal/store"
)

func seenPath(name string) string { return filepath.Join(store.Home, "seen", name) }

// saw notes that the machine is there now. That only informs, so it may fail.
func saw(name string) {
	if os.MkdirAll(filepath.Dir(seenPath(name)), 0o700) == nil {
		store.WriteAtomic(seenPath(name), []byte(time.Now().UTC().Format(time.RFC3339)), 0o600)
	}
}

// lastSeen is when the machine answered last, or zero.
func lastSeen(name string) time.Time {
	b, _ := os.ReadFile(seenPath(name))
	t, _ := time.Parse(time.RFC3339, string(b))
	return t
}
