//go:build linux || darwin

package machine

import (
	"fmt"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/store"
)

func newStrangers() *strangers {
	return &strangers{waiting: map[string]int{}, refused: map[string]int{}}
}

func TestOneAddressCantTakeAllPlaces(t *testing.T) {
	s := newStrangers()
	for range 10 * maxStrangers {
		s.enter("192.0.2.1")
	}
	if !s.enter("192.0.2.2") {
		t.Fatal("one address keeps all others out")
	}
	for i := range 10 * maxStrangers {
		s.enter(fmt.Sprint(i))
	}
	if s.all != maxStrangers {
		t.Fatalf("%d are in", s.all)
	}
	s.leave("192.0.2.1")
	if !s.enter("192.0.2.1") {
		t.Fatal("a free place stays empty")
	}
}

func TestSource(t *testing.T) {
	for from, want := range map[string]string{
		"192.0.2.1:5":               "192.0.2.1",
		"[::ffff:192.0.2.1]:5":      "192.0.2.1",
		"[2001:db8:1:2:3:4:5:6]:5":  "2001:db8:1:2::/64",
		"[2001:db8:1:2:9:9:9:9]:77": "2001:db8:1:2::/64",
	} {
		a, err := net.ResolveTCPAddr("tcp", from)
		if err != nil {
			t.Fatal(err)
		}
		if got := source(a); got != want {
			t.Errorf("%s: %s, want %s", from, got, want)
		}
	}
}

// Strangers can choose how often they knock, but not how long the log gets.
func TestRefusedStrangersInTheLog(t *testing.T) {
	store.Home = t.TempDir()
	s := newStrangers()
	s.refuse("127.0.0.1")
	for range 5000 {
		s.refuse("192.0.2.1")
	}
	for i := range 5000 {
		s.refuse(fmt.Sprint("x", i))
	}
	s.write()
	s.write()
	b, err := os.ReadFile(audit.LogPath())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != maxSources+1 {
		t.Fatalf("%d lines", n)
	}
	if !strings.Contains(string(b), "unknown (192.0.2.1)") || !strings.Contains(string(b), "refused, 5000 times") || strings.Contains(string(b), "127.0.0.1") {
		t.Fatal(string(b)[:300])
	}
}
