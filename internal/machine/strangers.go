//go:build linux || darwin

package machine

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/TheAlphaOnes/hop/internal/audit"
)

const (
	reportEvery = time.Minute
	maxSources  = 100 // that are told apart in one report
)

// strangers are connections that did not prove who they are yet. None of them can
// guess a key, but too many could keep out those who have one. So one address gets
// only a part of the places. An address is never locked out: behind a container or
// a router, all come from the same one.
type strangers struct {
	mu      sync.Mutex
	all     int
	waiting map[string]int
	refused map[string]int // since the last report
}

func (s *strangers) enter(from string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.all >= maxStrangers || s.waiting[from] >= maxFromOne {
		return false
	}
	s.all++
	s.waiting[from]++
	return true
}

func (s *strangers) leave(from string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all--
	if s.waiting[from]--; s.waiting[from] == 0 {
		delete(s.waiting, from)
	}
}

// Enter, Refused and Waiting count those who come over QUIC.
func (s *strangers) Enter(a net.Addr) (known func(), ok bool) {
	from := source(a)
	if !s.enter(from) {
		return nil, false
	}
	return sync.OnceFunc(func() { s.leave(from) }), true
}

func (s *strangers) Refused(a net.Addr) { s.refuse(source(a)) }

func (s *strangers) Waiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.all
}

// refuse counts one without a good key. hop share looks from this machine itself
// whether hop answers, with such a key.
func (s *strangers) refuse(from string) {
	if ip, err := netip.ParseAddr(from); err == nil && ip.IsLoopback() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.refused[from]; !known && len(s.refused) >= maxSources {
		from = "others"
	}
	s.refused[from]++
}

// report writes one line for each address and minute, so that nobody can fill the
// log of the owner.
func (s *strangers) report(ctx context.Context) {
	t := time.NewTicker(reportEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.write()
			return
		case <-t.C:
			s.write()
		}
	}
}

func (s *strangers) write() {
	s.mu.Lock()
	refused := s.refused
	s.refused = map[string]int{}
	s.mu.Unlock()
	for _, from := range slices.Sorted(maps.Keys(refused)) {
		audit.Note("unknown ("+from+")", "connect", "", fmt.Sprintf("refused, %d times", refused[from]))
	}
}

// source is the address without the port. A home gets a whole /64 of IPv6, so that
// counts as one.
func source(a net.Addr) string {
	from, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return a.String()
	}
	ip := from.Addr().Unmap().WithZone("")
	if ip.Is6() {
		if p, err := ip.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip.String()
}
