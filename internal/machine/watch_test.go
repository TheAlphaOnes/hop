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

func TestNewsOfAnOverload(t *testing.T) {
	low := &proto.Overload{Why: proto.LowMemory}
	most := &proto.Record{ID: "0123456789abcdef", State: proto.StateRunning}
	well, full := &sight{}, &sight{overload: low, most: most}
	for _, c := range []struct {
		before, now *sight
		want        string
	}{{well, full, proto.EventOverload}, {full, full, ""}, {full, well, proto.EventRelieved}, {nil, full, proto.EventState}, {full, &sight{overload: &proto.Overload{Why: proto.NoProcessor}}, proto.EventOverload}} {
		got := news(c.before, c.now)
		if c.want == "" && len(got) == 0 {
			continue
		}
		if len(got) != 1 || got[0].Event.Type != c.want || c.now == full && (got[0].Event.Overload != low || got[0].Event.Session != most) {
			t.Errorf("want %q, got %+v", c.want, got)
		}
	}
}

func TestMaxMemory(t *testing.T) {
	const gb = 1 << 30
	for s, want := range map[string]int64{"": 90 * (10 * gb / 100), "off": 0, "4G": 4 * gb, "800M": 800 << 20, "50%": 50 * (10 * gb / 100)} {
		if got := (Limits{Memory: s}).MaxMemory(10 * gb); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
	for _, s := range []string{"", "4", "0G", "100%", "-1G", "4g", "4GB"} {
		if CheckMemory(s) == nil {
			t.Error("took", s)
		}
	}
}
