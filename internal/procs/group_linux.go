package procs

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// Group is a cgroup of one session, with which the kernel holds its limits.
type Group struct {
	path string
	dir  *os.File
}

func groupPath(id string) string { return filepath.Join(cgroups, "hop", id) }

// NewGroup makes one, if this user may: root on a machine with cgroups version 2. In all
// other cases it gives nil, and the keeper has to watch by itself. A limit of 0 is none.
//
// The kernel counts swap on its own. Without swap, a limit is exact. With it, a small machine
// can go on with work that needs more than its memory, as it did without hop.
func NewGroup(id string, memory int64, swap bool, processes int) *Group {
	if memory == 0 && processes == 0 || os.Getuid() != 0 {
		return nil
	}
	// Somebody gave hop a share, such as a unit of systemd. Its work must stay in that.
	if _, _, limited := share(); limited {
		return nil
	}
	const both = "+memory +pids"
	if os.WriteFile(filepath.Join(cgroups, "cgroup.subtree_control"), []byte(both), 0) != nil {
		return nil
	}
	g := &Group{path: groupPath(id)}
	os.Mkdir(filepath.Dir(g.path), 0o755)
	set := func(name, value string) bool {
		return os.WriteFile(filepath.Join(g.path, name), []byte(value), 0) == nil
	}
	if os.WriteFile(filepath.Join(filepath.Dir(g.path), "cgroup.subtree_control"), []byte(both), 0) != nil || os.Mkdir(g.path, 0o755) != nil {
		return nil
	}
	if memory > 0 && !swap {
		set("memory.swap.max", "0") // the file is only there when the kernel can swap
	}
	good := (memory == 0 || set("memory.max", strconv.FormatInt(memory, 10)) && set("memory.oom.group", "1")) &&
		(processes == 0 || set("pids.max", strconv.Itoa(processes)))
	// A kernel with this file can also start a process right in a cgroup.
	if _, err := os.Stat(filepath.Join(g.path, "cgroup.kill")); err != nil || !good {
		os.Remove(g.path)
		return nil
	}
	var err error
	if g.dir, err = os.Open(g.path); err != nil {
		os.Remove(g.path)
		return nil
	}
	return g
}

// Hold makes a command start in the group.
func (g *Group) Hold(a *syscall.SysProcAttr) {
	if g != nil {
		a.UseCgroupFD, a.CgroupFD = true, int(g.dir.Fd())
	}
}

// Overran says whether the kernel ended the session because of its memory.
func (g *Group) Overran() bool {
	return g != nil && counted(filepath.Join(g.path, "memory.events"), "oom_kill") > 0
}

// Remove needs all of its processes to be over, which can take a moment.
func (g *Group) Remove() {
	if g == nil {
		return
	}
	g.dir.Close()
	for range 50 {
		if err := os.Remove(g.path); err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
