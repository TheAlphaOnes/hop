//go:build linux || darwin

package machine

import (
	"testing"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// A session that was not to be kept can be gone at the next look, with its end.
func TestNewsOfAForgottenSession(t *testing.T) {
	lives := proto.Record{ID: "0123456789abcdef", State: proto.StateRunning}
	over := proto.Record{ID: "fedcba9876543210", State: proto.StateEnded}
	got := news(&sight{sessions: []proto.Record{lives, over}}, &sight{})
	if len(got) != 1 || got[0].Event.Type != proto.EventEnded || got[0].Event.Session.ID != lives.ID || got[0].Event.Session.Lives() {
		t.Fatalf("%+v", got)
	}
}
