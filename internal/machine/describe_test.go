//go:build linux || darwin

package machine

import (
	"testing"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func TestDescribeKeepsTheLoginsOfAShell(t *testing.T) {
	got := describe(proto.Request{Op: "start", Terminal: &proto.Terminal{}, Logins: []string{"claude"}})
	if want := "[terminal] the shell [logins: claude]"; got != want {
		t.Fatalf("%q, not %q", got, want)
	}
}
