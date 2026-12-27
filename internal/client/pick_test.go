package client

import (
	"strings"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func TestSelectors(t *testing.T) {
	for text, want := range map[string]selector{
		"@any": {}, "@linux": {system: "linux"}, "@darwin": {system: "darwin"},
		"@arm64": {arch: "arm64"}, "@linux/arm64": {"linux", "arm64"},
	} {
		if got, err := parseSelector(text); err != nil || got != want {
			t.Errorf("%s: %+v %v", text, got, err)
		}
	}
	for _, text := range []string{"@", "@windowsxp", "@linux/", "@any/arm64", "@arm64/linux", "@linux/sparc", "@Linux"} {
		_, err := parseSelector(text)
		if p := proto.AsProblem(err); err == nil || p.Code != proto.BadRequest || !strings.Contains(p.Message, "@linux/arm64") {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestChoose(t *testing.T) {
	linux := func(name string, busy float64, sessions int) candidate {
		return candidate{name: name, info: proto.Info{System: "linux", Arch: "amd64", Mode: "full", Busy: &busy, Sessions: sessions}}
	}
	unknown := linux("unknown", 0, 0)
	unknown.info.Busy = nil
	mac := candidate{name: "mac", info: proto.Info{System: "darwin", Arch: "arm64", Mode: "sandbox"}}
	locked := linux("locked", 0, 0)
	locked.info.Mode = "read-only"
	off := candidate{name: "off", err: proto.NewProblem(proto.Unreachable, "gone")}

	for _, c := range []struct {
		all  []candidate
		want string
	}{
		{[]candidate{linux("a", 0.9, 0), linux("b", 0.1, 5), locked, off, mac}, "b"},
		{[]candidate{unknown, linux("full", 1.5, 0)}, "unknown"},
		{[]candidate{unknown, linux("idle", 0.99, 9)}, "idle"},
		{[]candidate{linux("a", 0.5, 2), linux("b", 0.5, 1)}, "b"},
		{[]candidate{linux("b", 0.5, 1), linux("a", 0.5, 1)}, "a"},
	} {
		if got, err := choose("@linux", selector{system: "linux"}, c.all); err != nil || got != c.want {
			t.Errorf("want %s, got %s %v", c.want, got, err)
		}
	}
	_, err := choose("@linux", selector{system: "linux"}, []candidate{locked, off, mac})
	want := "no machine fits @linux: locked is read-only, off is offline, mac is darwin/arm64"
	if p := proto.AsProblem(err); err == nil || p.Code != proto.NotFound || p.Message != want {
		t.Error(err)
	}
	if _, err := choose("@any", selector{}, nil); proto.AsProblem(err).Code != proto.NotFound {
		t.Error(err)
	}
}
