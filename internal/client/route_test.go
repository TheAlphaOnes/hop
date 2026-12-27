package client

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// fake is one try of a race: it ends after a while, or only when it is cancelled.
type fake struct {
	after time.Duration // 0 with no error: it never ends by itself
	err   error
	deaf  bool // does not see that it was cancelled
}

var never = fake{after: time.Hour}

// run races fake tries in the fake time of synctest, which also fails the test
// when a goroutine is left. It says when each try began, in milliseconds.
func run(ctx context.Context, fakes []fake, final error) (at int, err error, began map[int]int64, dropped []int, took time.Duration) {
	var mu sync.Mutex
	began = map[int]int64{}
	zero := time.Now()
	_, at, err = race(ctx, len(fakes), func(ctx context.Context, i int) (int, error) {
		mu.Lock()
		began[i] = time.Since(zero).Milliseconds()
		mu.Unlock()
		cancelled := ctx.Done()
		if fakes[i].deaf {
			cancelled = nil
		}
		select {
		case <-cancelled:
			return 0, errors.New("use of closed network connection")
		case <-time.After(fakes[i].after):
			return i, fakes[i].err
		}
	}, func(v int) { dropped = append(dropped, v) }, func(err error) bool { return final != nil && errors.Is(err, final) })
	return at, err, began, dropped, time.Since(zero)
}

func TestRace(t *testing.T) {
	refused := errors.New("refused")
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	for _, c := range []struct {
		name    string
		fakes   []fake
		at      int
		began   map[int]int64
		dropped []int
		took    time.Duration
	}{
		{"the first one is quick, so no other starts", []fake{{after: ms(10)}, {after: ms(1)}}, 0, map[int]int64{0: 0}, nil, ms(10)},
		{"a slow one gets company after a moment, in order", []fake{never, never, {after: ms(20)}}, 2, map[int]int64{0: 0, 1: 250, 2: 500}, nil, ms(520)},
		{"after a failure the next one starts at once", []fake{{after: ms(5), err: refused}, {after: ms(5), err: refused}, {after: ms(5)}}, 2, map[int]int64{0: 0, 1: 5, 2: 10}, nil, ms(15)},
		{"the first can still win, and the others are cancelled", []fake{{after: ms(300)}, never}, 0, map[int]int64{0: 0, 1: 250}, nil, ms(300)},
		{"a second success is dropped", []fake{{after: ms(300)}, {after: ms(100), deaf: true}}, 0, map[int]int64{0: 0, 1: 250}, []int{1}, ms(350)},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				at, err, began, dropped, took := run(t.Context(), c.fakes, nil)
				if err != nil || at != c.at || fmt.Sprint(began) != fmt.Sprint(c.began) || !slices.Equal(dropped, c.dropped) || took != c.took {
					t.Fatal(at, err, began, dropped, took)
				}
			})
		})
	}
}

func TestRaceWithoutAWinner(t *testing.T) {
	refused, closed := errors.New("refused"), errors.New("no access")
	t.Run("each says why", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, err, _, _, took := run(t.Context(), []fake{{after: time.Millisecond, err: refused}, never, {after: time.Millisecond, err: direct.ErrOtherKey}}, nil)
			var missed noRoute
			if !errors.As(err, &missed) || took != raceLimit || missed[0] != refused || missed[1] != context.DeadlineExceeded || missed[2] != direct.ErrOtherKey {
				t.Fatal(err, missed, took)
			}
		})
	})
	t.Run("a final error ends all", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, err, began, _, took := run(t.Context(), []fake{never, {after: time.Millisecond, err: closed}, never}, closed)
			if err != closed || len(began) != 2 || took >= time.Second {
				t.Fatal(err, began, took)
			}
		})
	})
	t.Run("the caller leaves", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if _, err, _, _, took := run(ctx, []fake{never, never}, nil); err != context.DeadlineExceeded || took != time.Second {
				t.Fatal(err, took)
			}
		})
	})
}

func TestRouteProblem(t *testing.T) {
	addresses := []string{"a:1", "b:2"}
	for _, c := range []struct {
		name   string
		missed noRoute
		code   string
	}{
		{"nobody there", noRoute{errRefused, context.DeadlineExceeded}, proto.Unreachable},
		{"all that answered had another key", noRoute{direct.ErrOtherKey, errRefused}, proto.WrongHost},
		{"the machine was also there", noRoute{direct.ErrOtherKey, fmt.Errorf("%w: %w", errRightKey, errors.New("cut off"))}, proto.Unreachable},
	} {
		p := routeProblem("box", addresses, c.missed)
		if p.Code != c.code || !strings.Contains(p.Message, "a:1: ") || !strings.Contains(p.Message, "b:2: ") {
			t.Error(c.name, p.Code, p.Message)
		}
	}
}

func TestAddresses(t *testing.T) {
	for text, want := range map[string]string{
		"box":           "box 0",
		"10.0.0.1:4671": "10.0.0.1 4671",
		"::1":           "::1 0",
		"[::1]":         "::1 0",
		"[::1]:4670":    "::1 4670",
		"-oProxy":       "",
		"a b":           "",
		"box:0":         "",
		"box:ssh":       "",
		"":              "",
	} {
		host, port, err := ParseAddress(text)
		if got := fmt.Sprintf("%s %d", host, port); err == nil && got != want || (err != nil) != (want == "") {
			t.Errorf("%q: %q %v", text, got, err)
		}
	}
	m := Machine{Address: "::1", Port: 4670, Also: []string{"box:22"}}
	if err := m.setAddresses(append(m.Addresses(), "[::1]:4670")); err != nil || !slices.Equal(m.Addresses(), []string{"[::1]:4670", "box:22"}) {
		t.Fatal(m, err)
	}
	if one := (Target{Machine: m}).at("box:22"); one.Address != "box" || one.Port != 22 || one.Also != nil {
		t.Fatal(one)
	}
}
