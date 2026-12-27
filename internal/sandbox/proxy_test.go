//go:build linux || darwin

package sandbox

import (
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/store"
)

func TestProxyLimits(t *testing.T) {
	old := store.Home
	store.Home = t.TempDir()
	defer func() { store.Home = old }()
	p := &proxy{spec: &Spec{ID: "s", Who: "w"}, seen: map[string]bool{}, many: map[bool]int{}}
	for i := range 500 {
		p.note(fmt.Sprint("no", i), true, "refused")
	}
	p.note("no1", false, "allowed")
	p.note("no1", false, "allowed")
	b, _ := os.ReadFile(audit.LogPath())
	if n := strings.Count(string(b), "\n"); n != maxSeen+2 || strings.Count(string(b), "s no1\",\"outcome\":\"allowed") != 1 || strings.Count(string(b), "more hosts") != 1 {
		t.Fatalf("%d lines\n%s", n, b[max(0, len(b)-600):])
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	few := &fewConns{Listener: l, slots: make(chan struct{}, 1)}
	defer l.Close()
	came := make(chan net.Conn, 2)
	go func() {
		for {
			c, err := few.Accept()
			if err != nil {
				return
			}
			came <- c
		}
	}()
	for range 2 {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	first := <-came
	select {
	case <-came:
		t.Fatal("too many")
	case <-time.After(200 * time.Millisecond):
	}
	first.Close()
	first.Close()
	(<-came).Close()
}
