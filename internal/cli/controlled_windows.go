package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

func runInSandbox() {}

// machineCommands has only the first one, to tell what to do instead.
func machineCommands() []*cobra.Command {
	return []*cobra.Command{{Use: "share", Short: "Not on Windows yet: use hop inside WSL to let agents work here", DisableFlagParsing: true,
		RunE: func(*cobra.Command, []string) error {
			return errors.New("there is no sandbox for Windows yet, so agents can't work here directly. Install the Linux hop in WSL 2 and run `hop share --direct` in it. To control other computers, this hop has all it needs")
		}}}
}

func otherMachineCommands() []*cobra.Command { return nil }
