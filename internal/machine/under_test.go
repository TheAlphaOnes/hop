//go:build linux || darwin

package machine

import (
	"reflect"
	"slices"
	"testing"
)

func TestRightsOnlyShrink(t *testing.T) {
	grant := func(g Grant) *Grant { return &g }
	s := &State{Grant: Grant{Mode: ModeFull}, Peers: map[string]Peer{
		"laptop": {Grant: grant(Grant{Mode: ModeSandbox, Hosts: []string{"a.com", "b.com"}, Logins: []string{"claude"}, Limits: Limits{Hours: 2, Memory: "10%"}})},
		"web":    {Under: "laptop", Grant: grant(Grant{Mode: ModeFull, Network: true, Read: []string{"/opt"}, Logins: []string{"claude", "codex"}, Limits: Limits{Hours: 5, Sessions: 3}})},
		"db":     {Under: "web", Grant: grant(Grant{Mode: ModeHost, Hosts: []string{"b.com", "c.com"}})},
		"other":  {},
		"orphan": {Under: "gone", Grant: grant(Grant{Mode: ModeFull})},
		"x":      {Under: "y"},
		"y":      {Under: "x"},
	}}
	for id, want := range map[string]Grant{
		"web":    {Mode: ModeSandbox, Hosts: []string{"a.com", "b.com"}, Logins: []string{"claude"}, Limits: Limits{Hours: 2, Sessions: 3, Memory: "10%"}},
		"db":     {Mode: ModeSandbox, Hosts: []string{"b.com"}, Limits: Limits{Hours: 2, Sessions: 3, Memory: "10%"}},
		"other":  {Mode: ModeFull},
		"orphan": {Mode: ModeRead},
		"x":      {Mode: ModeRead},
	} {
		if got := s.GrantOf(id); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", id, got, want)
		}
	}
	// Full rights are all rights, so what a list leaves out does not count.
	s.Peers["laptop"] = Peer{}
	if got := s.GrantOf("web"); !got.Network || len(got.Logins) != 2 || got.Mode != ModeFull {
		t.Errorf("%+v", got)
	}
	all := s.under("laptop")
	slices.Sort(all)
	if !slices.Equal(all, []string{"db", "laptop", "web"}) || len(s.under("x")) != 2 {
		t.Error(all)
	}
}
