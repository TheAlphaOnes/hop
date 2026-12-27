//go:build linux || darwin

package machine

import "testing"

// What takes a right away must be seen as that, or running work would keep it.
func TestSetNetwork(t *testing.T) {
	all, off := Network{All: true}, Network{}
	some := func(hosts ...string) Network { return Network{Hosts: hosts} }
	for _, c := range []struct {
		from, to Network
		less     bool
	}{
		{off, off, false}, {off, some("a.com"), false}, {off, all, false},
		{some("a.com"), all, false}, {some("a.com"), some("a.com", "b.com"), false},
		{some("a.com", "b.com"), some("a.com"), true}, {some("a.com"), some("b.com"), true}, {some("a.com"), off, true},
		{all, some("a.com"), true}, {all, off, true}, {all, all, false},
	} {
		g := Grant{Network: c.from.All, Hosts: c.from.Hosts}
		if less := g.setNetwork(c.to); less != c.less || g.Network != c.to.All || len(g.Hosts) != len(c.to.Hosts) {
			t.Errorf("from %v to %v: less is %v, now %v", c.from, c.to, less, g)
		}
	}
}
