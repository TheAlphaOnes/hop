//go:build linux || darwin

package procs

import (
	"os"
	"os/exec"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func TestOverloaded(t *testing.T) {
	const gb = 1 << 30
	for _, c := range []struct {
		s         State
		was, want string
	}{
		{State{Memory: 4 * gb, Free: gb}, "", ""},
		{State{Memory: 4 * gb, Free: gb / 4}, "", proto.LowMemory},
		{State{Memory: 4 * gb, Free: gb / 2}, "", ""},
		{State{Memory: 4 * gb, Free: gb / 2}, proto.LowMemory, proto.LowMemory}, // not clearly better yet
		{State{Memory: 4 * gb, Free: gb}, proto.LowMemory, ""},
		{State{Memory: 64 * gb, Free: 2 * gb}, "", ""}, // enough, also when it is only a small part
		{State{Memory: 4 * gb, Free: gb, Busy: 2.5}, "", ""},
		{State{Memory: 4 * gb, Free: gb, Busy: 3.5}, "", proto.NoProcessor},
		{State{Memory: 4 * gb, Free: gb, Busy: 2.5}, proto.NoProcessor, proto.NoProcessor},
		{State{}, "", ""}, // nothing is known
	} {
		if got := c.s.Overloaded(c.was); got != c.want {
			t.Errorf("%+v after %q: %q, want %q", c.s, c.was, got, c.want)
		}
	}
}

func TestNowAndUses(t *testing.T) {
	if s := Now(); s.Memory < 100<<20 || s.Free <= 0 || s.Free > s.Memory {
		t.Fatalf("%+v", s)
	}
	cmd := exec.Command("sleep", "20")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	if u := UsedByMine(); u.Processes < 1 || u.Memory <= 0 {
		t.Fatalf("%+v", u)
	}
	if u := Uses([]int{cmd.Process.Pid})[cmd.Process.Pid]; u.Processes < 1 || os.Getpid() < 2 {
		t.Fatalf("%+v", u)
	}
}
