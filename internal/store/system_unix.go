//go:build !windows

package store

import (
	"os"
	"syscall"
)

// lockFile waits for the lock. It ends when the file is closed.
func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

func replaceFile(from, to string) error { return os.Rename(from, to) }
