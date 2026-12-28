//go:build linux || darwin

// Package procs finds and ends the processes that a command started.
package procs

import (
	"syscall"
	"time"
)

// Variable marks what belongs to a session, in its environment.
const Variable = "HOP_SESSION"

type proc struct {
	pid, ppid, pgid int
	ticks           int64 // of a processor, on Linux
}

// below gives all processes that come from root, without root.
func below(root int, all []proc) []proc {
	from := map[int]bool{root: true}
	var found []proc
	for again := true; again; {
		again = false
		for _, p := range all {
			if from[p.ppid] && !from[p.pid] {
				from[p.pid], again = true, true
				found = append(found, p)
			}
		}
	}
	return found
}

// Kill ends a command and everything that it left behind, also what went
// into a process group of its own. A process can start another one while we
// look, so it looks again until nothing is found.
func Kill(main int, id string) {
	syscall.Kill(-main, syscall.SIGKILL)
	for range 50 {
		left := leftovers(main, id)
		if len(left) == 0 {
			return
		}
		for _, pid := range left {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
