package client

import (
	"syscall"

	"golang.org/x/sys/windows"
)

var errRefused error = windows.WSAECONNREFUSED

func ownGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}
