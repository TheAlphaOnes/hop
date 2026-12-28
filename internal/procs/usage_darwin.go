package procs

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Now looks at the machine. macOS says how many percent of the memory are left.
func Now() State {
	var s State
	total, err := unix.SysctlUint64("hw.memsize")
	left, err2 := unix.SysctlUint32("kern.memorystatus_level")
	if err == nil && err2 == nil {
		s.Memory = int64(total)
		s.Free = s.Memory / 100 * int64(min(left, 100))
	}
	if load, known := Load(); known {
		s.Busy = load / float64(runtime.NumCPU())
	}
	return s
}

// costs is what ps said last. macOS tells the memory of a process in no simpler way
// without cgo.
var costs = struct {
	sync.Mutex
	asked  time.Time
	memory map[int]int64
	cpu    map[int]time.Duration
}{}

func (p proc) cost() (memory int64, cpu time.Duration) {
	costs.Lock()
	defer costs.Unlock()
	if time.Since(costs.asked) > 500*time.Millisecond {
		costs.memory, costs.cpu = askPS()
		costs.asked = time.Now()
	}
	return costs.memory[p.pid], costs.cpu[p.pid]
}

func askPS() (map[int]int64, map[int]time.Duration) {
	memory, cpu := map[int]int64{}, map[int]time.Duration{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,rss=,time=").Output()
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		kb, _ := strconv.ParseInt(f[1], 10, 64)
		minutes, seconds, _ := strings.Cut(f[2], ":")
		m, _ := strconv.Atoi(minutes)
		s, _ := strconv.ParseFloat(seconds, 64)
		memory[pid], cpu[pid] = kb<<10, time.Duration(m)*time.Minute+time.Duration(s*float64(time.Second))
	}
	return memory, cpu
}

// Expendable is only for Linux: macOS chooses by itself.
func Expendable() (done func()) { return func() {} }
