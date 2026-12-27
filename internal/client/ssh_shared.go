package client

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/store"
)

const (
	// sharedFor is how long ssh keeps a connection that nobody uses.
	sharedFor = 60 * time.Second
	// longestSocket leaves room for what ssh adds, because the path of a socket
	// may have only about 100 characters.
	longestSocket = 80
)

// shared gives ssh the options to use one connection for many requests, which
// saves all the steps of a new one. Each request still gets a gate of its own,
// which looks at the rights again.
func shared(t Target) (options []string, used func()) {
	none := []string{"-o", "ControlMaster=no", "-o", "ControlPath=none"}
	nothing := func() {}
	// A code works for only one connection, and ssh on Windows can't do it.
	if runtime.GOOS == "windows" || t.fresh || strings.HasSuffix(t.key, ".once") {
		return none, nothing
	}
	key, err := os.ReadFile(t.key)
	if err != nil {
		return none, nothing
	}
	host, err := os.ReadFile(t.hostFile)
	if err != nil {
		return none, nothing
	}
	// All that makes it another machine, or another access to it, is in the name.
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q %d", key, host, t.User, t.Address, t.Port))
	path := filepath.Join(store.Home, "ssh", fmt.Sprintf("%x", sum[:8]))
	if len(path) > longestSocket || strings.ContainsAny(path, "\"\n") || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return none, nothing
	}
	mark := path + ".used"
	// After a sleep or in another network, an old connection is dead, and ssh
	// would only find out after a while. What still uses it is not disturbed.
	if st, err := os.Stat(mark); err != nil || time.Since(st.ModTime()) > sharedFor {
		os.Remove(path)
	}
	return []string{"-o", "ControlMaster=auto", "-o", "ControlPath=" + sshConfigQuote(path), "-o", fmt.Sprintf("ControlPersist=%d", int(sharedFor.Seconds()))},
		func() { os.WriteFile(mark, nil, 0o600) }
}
