//go:build linux || darwin

package machine

import (
	"strings"
	"testing"
)

// On a Mac, a sandboxed command can read the variables of other programs.
func TestPlainEnv(t *testing.T) {
	t.Setenv("OWNER_SECRET", "TOPSECRET")
	if env := strings.Join(plainEnv(), "\n"); strings.Contains(env, "TOPSECRET") || !strings.Contains(env, "HOME=") {
		t.Fatal(env)
	}
}
