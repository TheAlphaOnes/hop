//go:build !linux && !darwin

package cli

import (
	"errors"
	"runtime"

	"github.com/spf13/cobra"
)

func runInSandbox() {}

// machineCommands has only the first one, to tell what to do instead.
func machineCommands() []*cobra.Command {
	why := "agents can't work on this computer yet, because hop has no sandbox for its system. To control other computers, this hop has all it needs"
	if runtime.GOOS == "windows" {
		why += ". To let agents work here, install the Linux hop in WSL 2 and run `hop share --direct` in it"
	}
	return []*cobra.Command{{Use: "share", Short: "Not on this system yet: tells what to do instead", DisableFlagParsing: true,
		RunE: func(*cobra.Command, []string) error { return errors.New(why) }}}
}

func otherMachineCommands() []*cobra.Command { return nil }
