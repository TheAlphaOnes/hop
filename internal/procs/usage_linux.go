package procs

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const cgroups = "/sys/fs/cgroup"

// Now looks at the machine. It is cheap: three small files, and those of the cgroup.
func Now() State {
	var s State
	b, _ := os.ReadFile("/proc/meminfo")
	for line := range strings.Lines(string(b)) {
		name, value, _ := strings.Cut(line, ":")
		kb, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), " kB"), 10, 64)
		switch name {
		case "MemTotal":
			s.Memory = kb << 10
		case "MemAvailable":
			s.Free = kb << 10
		}
	}
	if limit, free, ok := share(); ok && limit < s.Memory {
		s.Memory, s.Free = limit, min(free, s.Free)
	}
	if load, known := Load(); known {
		s.Busy = load / float64(runtime.NumCPU())
	}
	return s
}

// share is the smallest limit of the cgroups that this process is in, such as that of its
// container, and what is free of it.
func share() (limit, free int64, ok bool) {
	b, _ := os.ReadFile("/proc/self/cgroup")
	_, own, found := strings.Cut(string(b), "0::/")
	if !found {
		return 0, 0, false
	}
	own, _, _ = strings.Cut(own, "\n")
	for dir := filepath.Join(cgroups, own); ; dir = filepath.Dir(dir) {
		if most, err := number(filepath.Join(dir, "memory.max")); err == nil && (!ok || most < limit) {
			used, _ := number(filepath.Join(dir, "memory.current"))
			limit, free, ok = most, max(0, most-used+cached(dir)), true
		}
		if dir == cgroups || !strings.HasPrefix(dir, cgroups) {
			return limit, free, ok
		}
	}
}

// number reads a file with one. "max" is not one.
func number(path string) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}

// cached is the part of the memory that the kernel gives back as soon as somebody needs it.
func cached(dir string) int64 { return counted(filepath.Join(dir, "memory.stat"), "inactive_file") }

// counted finds a line "name number" in a file.
func counted(path, name string) int64 {
	b, _ := os.ReadFile(path)
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) == 2 && f[0] == name {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n
		}
	}
	return 0
}

// cost is the memory that only this process has, and the time that it had a processor.
func (p proc) cost() (memory int64, cpu time.Duration) {
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(p.pid) + "/statm"); err == nil {
		if f := bytes.Fields(b); len(f) > 2 {
			resident, _ := strconv.ParseInt(string(f[1]), 10, 64)
			shared, _ := strconv.ParseInt(string(f[2]), 10, 64)
			memory = max(0, resident-shared) * int64(os.Getpagesize())
		}
	}
	return memory, time.Duration(p.ticks) * 10 * time.Millisecond // always 100 a second for programs
}

// Expendable makes the kernel choose what starts now before all else when no memory is
// left, so not the SSH server or a database. The function that it gives ends that.
func Expendable() (done func()) {
	const path, wanted = "/proc/self/oom_score_adj", 500
	was, err := number(path)
	if err != nil || was >= wanted {
		return func() {}
	}
	os.WriteFile(path, []byte(strconv.Itoa(wanted)), 0)
	return func() { os.WriteFile(path, []byte(strconv.FormatInt(was, 10)), 0) }
}
