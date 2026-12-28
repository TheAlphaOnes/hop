//go:build linux || darwin

package procs

import (
	"os"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

const (
	// The memory is low when less than a tenth is left, or this much on a big machine.
	enoughFree = 1 << 30
	// A build may well want each processor twice. From here on, all of it only waits.
	tooBusy = 3.0
)

// State is how the machine is. What is not known is 0.
type State struct {
	Memory, Free int64   // bytes; in a container, its share
	Busy         float64 // load of the last minute for each processor
}

// Overloaded says what the machine has too little of: proto.LowMemory, proto.NoProcessor or
// nothing. One that was overloaded has to get clearly better first, or the news
// would go back and forth.
func (s State) Overloaded(was string) string {
	low, busy := min(s.Memory/10, enoughFree), tooBusy
	if was != "" {
		low, busy = low*3/2, busy*2/3
	}
	switch {
	case s.Memory > 0 && s.Free < low:
		return proto.LowMemory
	case s.Busy >= busy:
		return proto.NoProcessor
	}
	return ""
}

// Uses adds up a session, from the first process of its command. The parent of that
// one is its keeper, which also gets the orphans.
func Uses(commands []int) map[int]proto.Uses {
	all := allProcs()
	parent := map[int]int{}
	for _, p := range all {
		parent[p.pid] = p.ppid
	}
	found := map[int]proto.Uses{}
	for _, pid := range commands {
		if keeper := parent[pid]; keeper > 1 {
			found[pid] = usedBelow(keeper, all)
		}
	}
	return found
}

// UsedByMine is the same for the keeper itself.
func UsedByMine() proto.Uses { return usedBelow(os.Getpid(), allProcs()) }

func usedBelow(root int, all []proc) proto.Uses {
	var u proto.Uses
	for _, p := range below(root, all) {
		memory, cpu := p.cost()
		u.Memory += memory
		u.CPU += cpu
		u.Processes++
	}
	return u
}
