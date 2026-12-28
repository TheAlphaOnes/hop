//go:build linux || darwin

package session

import (
	"fmt"
	"time"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/notify"
	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

const (
	guardEvery = time.Second
	// A machine that stays overloaded is no news again before this.
	tellAgain = 30 * time.Minute
)

// guard holds the limits of memory and processes where the kernel does not, and tells
// the owner when the machine runs out of memory because of this session.
func (k *keeper) guard() {
	tick := time.NewTicker(guardEvery)
	defer tick.Stop()
	why, told := "", time.Time{}
	for range tick.C {
		k.mu.Lock()
		over := k.end != nil || k.stopping != nil
		k.mu.Unlock()
		if over {
			return
		}
		now := procs.Now()
		if k.group == nil {
			k.hold(now)
		}
		before := why
		why = now.Overloaded(why)
		if why == proto.LowMemory && before != why && time.Since(told) > tellAgain && k.biggest() {
			told = time.Now()
			k.warn(now)
		}
	}
}

// hold stops a session that takes too much. To add up all processes costs more than to look at
// the machine, so it does that only when the session could be over its limit.
func (k *keeper) hold(now procs.State) {
	memory, processes := k.spec.MaxMemory, k.spec.MaxProcesses
	if (memory == 0 || now.Memory-now.Free < memory) && processes == 0 {
		return
	}
	u := procs.UsedByMine()
	switch {
	case memory > 0 && u.Memory > memory:
		k.stop(proto.EndTooMuch, tooMuch(memory))
		if now.Overloaded("") == proto.LowMemory { // no time to be polite
			procs.Kill(k.rec.PID, k.spec.ID)
		}
	case processes > 0 && u.Processes > processes:
		k.stop(proto.EndTooMuch, fmt.Sprintf("it had more than %d processes, the limit that the owner of this machine set", processes))
		procs.Kill(k.rec.PID, k.spec.ID)
	}
}

func tooMuch(memory int64) string {
	return fmt.Sprintf("it needed more than %s of memory, the limit of this machine; its owner can change it with `hop mode --max-memory`", proto.Bytes(memory))
}

// biggest says whether no other session on this machine takes more memory.
func (k *keeper) biggest() bool {
	r, _, ok := Biggest("", nil)
	return ok && r.ID == k.spec.ID
}

// Measured is what sessions took at one look, by their ids.
type Measured map[string]proto.Uses

// Measure fills in what the sessions that live take now.
func Measure(all []proto.Record) Measured {
	var pids []int
	for _, r := range all {
		if r.Lives() && r.PID > 0 {
			pids = append(pids, r.PID)
		}
	}
	m := Measured{}
	if len(pids) == 0 {
		return m
	}
	found := procs.Uses(pids)
	for i, r := range all {
		if u, ok := found[r.PID]; ok && r.Lives() {
			all[i].Uses, m[r.ID] = &u, u
		}
	}
	return m
}

// Biggest gives the session of a peer, or of all, that takes the most memory. With an earlier
// look, it is the one that had the processors the most since then.
func Biggest(peer string, before Measured) (most proto.Record, now Measured, ok bool) {
	all, err := All(peer)
	if err != nil {
		return most, nil, false
	}
	now = Measure(all)
	cost := func(r proto.Record) int64 {
		if before != nil {
			return int64(r.Uses.CPU - before[r.ID].CPU)
		}
		return r.Uses.Memory
	}
	for _, r := range all {
		if r.Uses != nil && (!ok || cost(r) > cost(most)) {
			most, ok = r, true
		}
	}
	return most, now, ok
}

func (k *keeper) warn(now procs.State) {
	o := proto.Overload{Why: proto.LowMemory, Memory: now.Memory, Free: now.Free}
	audit.Note(k.spec.Who, "overloaded", k.spec.ID, o.String())
	if k.spec.Notify == "" {
		return
	}
	what := "a job"
	if k.rec.Agent != "" {
		what = k.rec.Agent
	}
	text := fmt.Sprintf("%s: %s. Of hop, %s (%s) takes the most: %s", k.spec.Machine, o, what, k.spec.ID, procs.UsedByMine())
	if err := notify.Send(k.spec.Notify, text); err != nil {
		audit.Note(k.spec.Who, "notify", k.spec.ID, "failed: "+err.Error())
	}
}
