//go:build linux || darwin

package sandbox

import (
	"net/netip"
	"testing"
)

func TestHostRules(t *testing.T) {
	for _, c := range []struct {
		rule, host, port string
		want             bool
	}{
		{"github.com", "github.com", "443", true},
		{"github.com", "github.com", "22", false},
		{"github.com", "api.github.com", "443", false},
		{"github.com", "evilgithub.com", "443", false},
		{"*.github.com", "api.github.com", "443", true},
		{"*.github.com", "github.com", "443", false},
		{"*.github.com", "evilgithub.com", "443", false},
		{"*.github.com", "github.com.evil.org", "443", false},
		{"GitHub.com.", "github.com", "80", true},
		{"example.com:8080", "example.com", "8080", true},
		{"example.com:8080", "example.com", "443", false},
		{"192.168.1.20:8080", "192.168.1.20", "8080", true},
		{"192.168.1.20", "192.168.1.21", "80", false},
		{"192.168.1.20", "::ffff:192.168.1.20", "80", true},
		{"[fd00::1]:81", "fd00::1", "81", true},
		{"fd00::1", "fd00::1", "443", true},
	} {
		rule, err := CleanHost(c.rule)
		if err != nil {
			t.Errorf("%s: %v", c.rule, err)
		} else if got := hostMatches(rule, c.host, c.port); got != c.want {
			t.Errorf("%s for %s:%s: %v", c.rule, c.host, c.port, got)
		}
	}
	for _, bad := range []string{"", "*", "*.com:x", "localhost", "a b.com", "http://a.com", "a.com/x", "a.*.com", "a.com:0", "127.0.0.1", "::1", "0.0.0.0", "2130706433"} {
		if r, err := CleanHost(bad); err == nil {
			t.Errorf("%q became %q", bad, r)
		}
	}
	for ip, want := range map[string]bool{"140.82.112.3": true, "2606:4700::1": true, "10.0.0.1": false, "192.168.1.1": false, "127.0.0.1": false,
		"169.254.169.254": false, "100.100.100.100": false, "0.0.0.0": false, "::1": false, "fd00::1": false, "fe80::1": false,
		"::ffff:127.0.0.1": false, "64:ff9b::7f00:1": false, "224.0.0.1": false} {
		if got := public(netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s: %v", ip, got)
		}
	}
}
