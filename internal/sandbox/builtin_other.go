//go:build !linux

package sandbox

import (
	"errors"
	"os/exec"
)

var errOnlyLinux = errors.New("the built-in sandbox is only for Linux")

func builtinReady() error { return errOnlyLinux }

func builtin(Spec, map[string]string) (*exec.Cmd, error) { return nil, errOnlyLinux }

func RunWall() error { return errOnlyLinux }

func runInit(string, []string) error { return errOnlyLinux }
