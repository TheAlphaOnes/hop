package procs

import "syscall"

// Group is only for Linux. Here the keeper always watches by itself.
type Group struct{}

func NewGroup(string, int64, bool, int) *Group { return nil }
func (*Group) Hold(*syscall.SysProcAttr)       {}
func (*Group) Overran() bool                   { return false }
func (*Group) Remove()                         {}
