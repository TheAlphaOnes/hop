//go:build linux || darwin

package machine

import (
	"slices"
	"testing"
)

func TestOwnAddresses(t *testing.T) {
	ts := []string{"100.64.0.1", "fd7a::1"}
	for _, c := range []struct {
		name, local string
		want        []string
	}{
		{"box.tail.ts.net", "192.168.1.5", []string{"box.tail.ts.net", "192.168.1.5"}},
		{"box.tail.ts.net", "100.64.0.1", []string{"box.tail.ts.net"}},
		{"box.tail.ts.net", "", []string{"box.tail.ts.net"}},
		{"", "192.168.1.5", []string{"192.168.1.5"}},
		{"", "", nil},
	} {
		if got := ownAddresses(c.name, ts, c.local, false); !slices.Equal(got, c.want) {
			t.Errorf("%q %q: %q", c.name, c.local, got)
		}
	}
	if got := ownAddresses("", nil, "172.20.1.2", true); !slices.Equal(got, []string{"172.20.1.2", "127.0.0.1"}) {
		t.Errorf("in WSL: %q", got)
	}
}

func TestAddressesWithCommas(t *testing.T) {
	if got := SplitAddresses(" a, b ,,c"); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatal(got)
	}
	if !GoodAddresses("box.local,::1") || GoodAddresses("a b") || GoodAddresses(",") {
		t.Fatal("wrong")
	}
}

func TestOnInternet(t *testing.T) {
	for address, want := range map[string]bool{
		"203.0.113.5": true, "2001:db8::1": true, "box.example.com": true,
		"192.168.1.5": false, "10.0.0.1": false, "127.0.0.1": false, "::1": false, "fd00::1": false, "::ffff:192.168.1.5": false,
		"100.84.1.2": false, "box.my-net.ts.net": false, "box.local": false, "box": false,
	} {
		if OnInternet(address) != want {
			t.Errorf("%s: not %v", address, want)
		}
	}
}
