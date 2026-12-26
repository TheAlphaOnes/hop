//go:build !windows

package client

import "syscall"

var errRefused error = syscall.ECONNREFUSED

func ownGroup() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
