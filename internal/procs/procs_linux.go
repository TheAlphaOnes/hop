package procs

import (
	"bytes"
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func allProcs() []proc {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var all []proc
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// The name is in brackets and can hold anything, also brackets.
		f := bytes.Fields(b[bytes.LastIndexByte(b, ')')+1:])
		if len(f) < 13 {
			continue
		}
		ppid, _ := strconv.Atoi(string(f[1]))
		pgid, _ := strconv.Atoi(string(f[2]))
		user, _ := strconv.ParseInt(string(f[11]), 10, 64)
		system, _ := strconv.ParseInt(string(f[12]), 10, 64)
		all = append(all, proc{pid, ppid, pgid, user + system})
	}
	return all
}

// AdoptOrphans makes this process the parent of what its children leave behind.
func AdoptOrphans() error {
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
}

func leftovers(main int, _ string) []int {
	self := os.Getpid()
	var pids []int
	for _, p := range below(self, allProcs()) {
		if p.pid == main {
			continue // its own goroutine waits for it
		}
		if p.ppid == self {
			var st syscall.WaitStatus
			if got, _ := syscall.Wait4(p.pid, &st, syscall.WNOHANG, nil); got == p.pid {
				continue
			}
		}
		pids = append(pids, p.pid)
	}
	return pids
}

// DieTogether ends the command when its keeper is killed.
func DieTogether(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGKILL }

// SignalCommand goes past bubblewrap: a signal to bubblewrap itself would end
// the sandbox at once, and the command could not save its work.
func SignalCommand(main int, host bool, sig syscall.Signal) {
	if !host {
		all := allProcs()
		for _, first := range all {
			if first.ppid != main {
				continue
			}
			for _, p := range all {
				if p.ppid == first.pid {
					// The first process of the sandbox is in this group too. The kernel
					// keeps such a signal from it, because it has no handler.
					if p.pgid > 1 && p.pgid != main {
						syscall.Kill(-p.pgid, sig)
					} else {
						syscall.Kill(p.pid, sig)
					}
					return
				}
			}
		}
	}
	syscall.Kill(-main, sig)
}

// The kernel does all of this on Linux: see adoptOrphans and dieTogether.
func WatchFamily(int) {}

// CleanLost takes away the cgroup, which a killed keeper leaves empty.
func CleanLost(_ int, id string, _ int64) { os.Remove(groupPath(id)) }

func BeganAt(int) int64 { return 0 }
