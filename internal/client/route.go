package client

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// A machine with several addresses is reached at the one that works now. Success
// always means that the other side proved to hold the key of the machine,
// because in another network another computer can have the same address.

const (
	// raceStagger is how long one address has before the next is tried too.
	raceStagger = 250 * time.Millisecond
	raceLimit   = 10 * time.Second
	// rememberFor is how long the address that worked is used without a race, so
	// that a burst of requests makes one.
	rememberFor = time.Minute
	// knownWait is how many seconds ssh gets for the remembered address, because
	// there are others to try after it.
	knownWait = 4
)

// noRoute is why each address failed, in their order.
type noRoute []error

func (noRoute) Error() string { return "no address answers" }

// race tries 0 to n-1. It starts the next one when the one before has not ended
// after raceStagger, or has failed. The first success wins, and what succeeds
// later is dropped. A final error ends all. It returns when all tries have.
func race[T any](ctx context.Context, n int, try func(context.Context, int) (T, error), drop func(T), final func(error) bool) (won T, at int, err error) {
	within, cancel := context.WithTimeout(ctx, raceLimit)
	defer cancel()
	type result struct {
		i   int
		v   T
		err error
	}
	results := make(chan result)
	next := time.NewTimer(raceStagger)
	defer next.Stop()
	started, running := 0, 0
	start := func() {
		if started == n || within.Err() != nil {
			return
		}
		i := started
		started, running = started+1, running+1
		next.Reset(raceStagger)
		go func() {
			v, err := try(within, i)
			results <- result{i, v, err}
		}()
	}
	at = -1
	missed := make(noRoute, n)
	var fatal error
	for start(); running > 0; {
		select {
		case <-next.C:
			start()
		case r := <-results:
			running--
			switch over := at >= 0 || fatal != nil; {
			case r.err == nil && !over:
				won, at = r.v, r.i
				cancel()
			case r.err == nil:
				drop(r.v)
			case over:
			case final(r.err):
				fatal = r.err
				cancel()
			default:
				// What a try says when its time is up tells nothing.
				if missed[r.i] = r.err; within.Err() != nil && !errors.Is(r.err, direct.ErrOtherKey) {
					missed[r.i] = within.Err()
				}
				start()
			}
		}
	}
	switch {
	case at >= 0:
		return won, at, nil
	case fatal != nil:
		return won, at, fatal
	case ctx.Err() != nil:
		return won, at, ctx.Err()
	}
	return won, at, missed
}

// errRightKey marks a try that found the machine, and failed after that.
var errRightKey = errors.New("the machine is there")

// routeProblem says why no address led to the machine. It speaks of another key
// only when all that showed a key showed a wrong one.
func routeProblem(name string, addresses []string, err error) *proto.Problem {
	var missed noRoute
	if !errors.As(err, &missed) {
		if p := (*proto.Problem)(nil); errors.As(err, &p) {
			return p
		}
		return directProblem(name, false, err)
	}
	wrong, right := false, false
	reasons := make([]string, len(addresses))
	for i, a := range addresses {
		wrong = wrong || errors.Is(missed[i], direct.ErrOtherKey)
		right = right || errors.Is(missed[i], errRightKey)
		reasons[i] = a + ": " + reason(missed[i])
	}
	each := strings.Join(reasons, "; ")
	if wrong && !right {
		return proto.NewProblem(proto.WrongHost, "can't talk to %s: it has another key than when you paired it. If the machine was not set up again, somebody may be in between (%s)", name, each)
	}
	return proto.NewProblem(proto.Unreachable, "can't talk to %s: none of its addresses answers (%s)", name, each)
}

// reason says in a few words why one address failed.
func reason(err error) string {
	var op *net.OpError
	var lookup *net.DNSError
	var late net.Error
	switch {
	case err == nil:
		return "not tried"
	case errors.Is(err, direct.ErrOtherKey):
		return "another key"
	case errors.Is(err, errRefused):
		return "nothing listens there"
	case errors.Is(err, direct.ErrSilent):
		return "no answer over UDP"
	case errors.As(err, &lookup):
		return "no such name"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), errors.As(err, &late) && late.Timeout():
		return "no answer"
	case errors.As(err, &op):
		return proto.Printable(op.Err.Error())
	}
	return proto.Printable(err.Error())
}

func routePath(name string) string { return filepath.Join(store.Home, "routes", name) }

// A name can't begin with a dot, so this is the file of no other machine.
func routeLockPath(name string) string { return routePath("."+name) + ".lock" }

// recall gives the address that worked since then, if it is still in the list.
func recall(t Target, since time.Time) string {
	st, err := os.Stat(routePath(t.Name))
	if err != nil || st.ModTime().Before(since) {
		return ""
	}
	b, err := os.ReadFile(routePath(t.Name))
	if err != nil || !slices.Contains(t.Addresses(), string(b)) {
		return ""
	}
	return string(b)
}

// remembersFrom is how old a memory may be. A fresh target takes none that is there.
func (t Target) remembersFrom() time.Time {
	if t.fresh {
		return time.Now()
	}
	return time.Now().Add(-rememberFor)
}

// remember keeps the address that worked, also for other processes. It only saves
// time, so it may fail.
func remember(name, address string) {
	if os.MkdirAll(filepath.Dir(routePath(name)), 0o700) == nil {
		store.WriteAtomic(routePath(name), []byte(address), 0o600)
	}
}

func forgetRoute(name string) { os.Remove(routePath(name)) }

// UsedAddress is the address at which the machine answered just now, or empty.
func UsedAddress(name string) string {
	t, err := FindMachine(name)
	if err != nil {
		return ""
	}
	return recall(t, time.Now().Add(-rememberFor))
}

// raceDirect connects to the machine at any of its addresses. The remembered one
// is tried first, so a dead one costs little and needs no second round.
func raceDirect(ctx context.Context, t Target, hostKey string, key ed25519.PrivateKey) (wired, *proto.Problem) {
	addresses := t.Addresses()
	known := recall(t, t.remembersFrom())
	if known != "" {
		addresses = append([]string{known}, slices.DeleteFunc(addresses, func(a string) bool { return a == known })...)
	}
	w, at, err := race(ctx, len(addresses), func(ctx context.Context, i int) (wired, error) {
		w, proven, err := t.reach(ctx, addresses[i], hostKey, key)
		switch {
		case !proven:
			return nil, err
		case err == nil:
			return w, nil
		case refusedByPeer(err): // the machine itself said no, so no other address will do
			return nil, directProblem(t.Name, true, err)
		}
		return nil, fmt.Errorf("%w: %w", errRightKey, err)
	}, func(w wired) { w.Close() }, func(err error) bool {
		var p *proto.Problem
		return errors.As(err, &p)
	})
	if err != nil {
		return nil, routeProblem(t.Name, addresses, err)
	}
	if addresses[at] != known {
		remember(t.Name, addresses[at])
	}
	return w, nil
}

var errProven = errors.New("the key is proven")

// probe asks an SSH server only to prove that it holds the key of the machine.
// It ends there and logs in nowhere.
func probe(ctx context.Context, address, hostKey string) error {
	pinned, err := base64.StdEncoding.DecodeString(hostKey)
	if err != nil {
		return err
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	_, _, _, err = ssh.NewClientConn(c, address, &ssh.ClientConfig{
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
		// This runs after the server signed with the key.
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if !bytes.Equal(k.Marshal(), pinned) {
				return direct.ErrOtherKey
			}
			return errProven
		}})
	if errors.Is(err, errProven) {
		return nil
	}
	return err
}

// findSSH probes for the address to give to ssh. An SSH server blocks a computer
// that too often connects without logging in, so probes have to be rare: of all
// processes that want to know at once, one asks and the others take its answer.
func findSSH(ctx context.Context, t Target) (string, *proto.Problem) {
	since := t.remembersFrom()
	defer lockRoute(t.Name)()
	if known := recall(t, since); known != "" {
		return known, nil
	}
	addresses := t.Addresses()
	hostKey, err := pinnedKey(t)
	if err != nil {
		return "", proto.AsProblem(err)
	}
	_, at, err := race(ctx, len(addresses), func(ctx context.Context, i int) (struct{}, error) {
		return struct{}{}, probe(ctx, addresses[i], hostKey)
	}, func(struct{}) {}, func(error) bool { return false })
	if err != nil {
		return "", routeProblem(t.Name, addresses, err)
	}
	remember(t.Name, addresses[at])
	return addresses[at], nil
}

// lockRoute lets one process at a time look for a machine. Without the lock, it
// only looks more often.
func lockRoute(name string) (unlock func()) {
	if os.MkdirAll(filepath.Dir(routePath(name)), 0o700) == nil {
		if unlock, err := store.Lock(filepath.Join("routes", "."+name)); err == nil {
			return unlock
		}
	}
	return func() {}
}

// dialAnySSH is dial for a machine with several addresses. The remembered one goes
// straight to ssh, which also keeps using a shared connection to it.
func dialAnySSH(ctx context.Context, t Target, req proto.Request) (*link, error) {
	if known := recall(t, t.remembersFrom()); known != "" {
		l, err := dialSSH(ctx, t.at(known), req, knownWait)
		if err != nil || l.answered() {
			return l, err
		}
		forgetRoute(t.Name)
		// Asking again is safe only when the request did not arrive.
		if !l.neverReached() {
			return l, nil
		}
	}
	found, missed := findSSH(ctx, t)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	first := t.Addresses()[0]
	l, err := dialSSH(ctx, t.at(cmp.Or(found, first)), req, sshWait)
	if err != nil || found != "" {
		return l, err
	}
	// The first address may be a name of ~/.ssh/config, which only ssh knows.
	switch {
	case l.answered():
		remember(t.Name, first)
	case l.neverReached():
		l.failed = missed
	}
	return l, nil
}

// AddressState is how one address of a machine does.
type AddressState struct {
	Address      string `json:"address"`
	Answers      bool   `json:"answers"` // with the key of the machine
	Milliseconds int64  `json:"milliseconds,omitempty"`
	Used         bool   `json:"used"` // the next connection takes it
	Error        string `json:"error,omitempty"`
}

// CheckAddresses asks at each address of a machine whether it is there.
func CheckAddresses(ctx context.Context, name string) ([]AddressState, error) {
	t, err := FindMachine(name)
	if err != nil {
		return nil, err
	}
	hostKey, err := pinnedKey(t)
	if err != nil {
		return nil, err
	}
	try := func(ctx context.Context, address string) (proven bool, err error) {
		return false, probe(ctx, address, hostKey)
	}
	if t.Via == keys.Direct {
		key, err := keys.ReadPrivateKey(t.key)
		if err != nil {
			return nil, err
		}
		try = func(ctx context.Context, address string) (bool, error) {
			w, proven, err := welcomed(ctx, address, hostKey, key)
			if err == nil {
				w.Close()
			}
			return proven, err
		}
	}
	list := make([]AddressState, len(t.Addresses()))
	var all sync.WaitGroup
	for i, a := range t.Addresses() {
		all.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, raceLimit)
			defer cancel()
			began := time.Now()
			proven, err := try(ctx, a)
			list[i] = AddressState{Address: a, Answers: err == nil, Milliseconds: time.Since(began).Milliseconds()}
			switch {
			case err == nil:
			case proven && refusedByPeer(err):
				list[i].Error = "it doesn't accept this computer any more"
			case ctx.Err() != nil:
				list[i].Error = reason(ctx.Err())
			default:
				list[i].Error = reason(err)
			}
		})
	}
	all.Wait()
	known := recall(t, t.remembersFrom())
	used := slices.IndexFunc(list, func(s AddressState) bool { return s.Answers && s.Address == known })
	if used < 0 {
		used = slices.IndexFunc(list, func(s AddressState) bool { return s.Answers })
	}
	if used >= 0 {
		list[used].Used = true
	}
	return list, ctx.Err()
}
