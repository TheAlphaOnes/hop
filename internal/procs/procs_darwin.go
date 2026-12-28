package procs

import (
	"bytes"
	"os"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func AdoptOrphans() error { return nil }

func DieTogether(*syscall.SysProcAttr) {}

func SignalCommand(main int, _ bool, sig syscall.Signal) { syscall.Kill(-main, sig) }

// seen has the processes of the command, with the time when each one began,
// because an id can belong to another program later.
var seen = struct {
	sync.Mutex
	began map[int]int64
}{began: map[int]int64{}}

func processes() ([]proc, map[int]int64) {
	list, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil, nil
	}
	all, began := []proc{}, map[int]int64{}
	for _, p := range list {
		if p.Proc.P_stat == 5 { // a zombie
			continue
		}
		pid := int(p.Proc.P_pid)
		all = append(all, proc{pid: pid, ppid: int(p.Eproc.Ppid), pgid: int(p.Eproc.Pgid)})
		began[pid] = p.Proc.P_starttime.Nano()
	}
	return all, began
}

func allProcs() []proc {
	all, _ := processes()
	return all
}

func look(main int) (all []proc, began map[int]int64) {
	all, began = processes()
	seen.Lock()
	defer seen.Unlock()
	if t, ok := began[main]; ok {
		seen.began[main] = t
	}
	for pid, t := range seen.began {
		if began[pid] != t {
			delete(seen.began, pid)
			continue
		}
		for _, p := range below(pid, all) {
			seen.began[p.pid] = began[p.pid]
		}
	}
	return all, began
}

// WatchFamily remembers what the command starts. macOS gives orphans to
// launchd, and then nothing shows any more where they came from.
func WatchFamily(main int) {
	for {
		look(main)
		time.Sleep(300 * time.Millisecond)
	}
}

// leftovers also goes by the mark in the environment, for what came and left
// its parent between two looks. A program that does this on purpose and hides
// its environment gets away, but not out of its sandbox.
func leftovers(main int, id string) []int {
	all, _ := look(main)
	mark := []byte("\x00" + Variable + "=" + id + "\x00")
	seen.Lock()
	defer seen.Unlock()
	var pids []int
	for _, p := range all {
		if p.pid == main || p.pid == os.Getpid() {
			continue
		}
		if _, ours := seen.began[p.pid]; ours || p.pgid == main {
			pids = append(pids, p.pid)
		} else if b, err := unix.SysctlRaw("kern.procargs2", p.pid); err == nil && bytes.Contains(append(b, 0), mark) {
			pids = append(pids, p.pid)
		}
	}
	return pids
}

func BeganAt(pid int) int64 {
	_, began := processes()
	return began[pid]
}

// CleanLost ends what a killed keeper left behind.
func CleanLost(pid int, id string, began int64) {
	if pid > 1 && began != 0 && BeganAt(pid) == began {
		Kill(pid, id)
	}
}
