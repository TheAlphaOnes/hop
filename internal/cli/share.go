//go:build linux || darwin

package cli

import (
	"cmp"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/machine"
)

// tellAutostart says what happens after a restart. That hop can't start by itself
// is no reason to fail: it listens now.
func tellAutostart(when string, err error) {
	if err != nil {
		fmt.Printf("After a restart of this machine, run `hop serve`: %v.\n", err)
		return
	}
	fmt.Printf("It starts again by itself %s.\n", when)
}

// share makes a code, and says all that one has to know about it.
func share(o machine.ShareOptions) (keys.Code, error) {
	code, err := machine.Share(o)
	if err != nil {
		return code, err
	}
	s, err := machine.LoadState()
	if err != nil {
		return code, err
	}
	way := "SSH"
	if code.Via == keys.Direct {
		way = "direct, without SSH"
	}
	mode := s.Mode
	if o.Mode != "" {
		mode = o.Mode + " (only for who uses this code)"
	}
	fmt.Printf("Reachable at:  %s (port %d, %s)\nMode:          %s\nShared folder: %s\n", code.Address, code.Port, way, mode, s.Workspace)
	tellSandbox(cmp.Or(o.Mode, s.Mode))
	if code.Via == keys.Direct {
		fmt.Println("hop listens in the background now, until `hop serve --stop`.")
		tellAutostart(machine.Autostart(o.Listen))
	}
	fmt.Printf("\nPaste this on your agent's computer. The code works once, within %d minutes, so keep it\nprivate. The connection that it makes never expires:\n\n  hop add %s\n\n", int(o.Life.Minutes()), code)
	return code, nil
}

func shareCommand() *cobra.Command {
	var o machine.ShareOptions
	c := &cobra.Command{Use: "share", Short: "Let another computer in, with a one-time code",
		Example: "  hop share --direct                 without SSH, for home, Tailscale and containers\n  hop share --direct=false           over the SSH server of this machine\n  hop share                          asks for all of this\n  hop share --direct --mode full     a server that is all for agents: no sandbox, no questions", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().NFlag() == 0 && inTerminal() {
				return guidedShare(cmd.Context(), newLines())
			}
			if err := o.Fill(cmd.Flags().Changed("direct")); err != nil {
				return err
			}
			_, err := share(o)
			return err
		}}
	c.Flags().StringVar(&o.Address, "address", "", "IP, domain or Tailscale name (found by itself)")
	c.Flags().IntVar(&o.Port, "port", 0, "port of SSH, or of hop with --direct (default from hop config)")
	c.Flags().BoolVar(&o.Direct, "direct", false, "without SSH: hop itself listens, and lets in only paired computers")
	c.Flags().StringVar(&o.Mode, "mode", "", "rights of the computer that uses this code: read-only, sandbox, host, or full (default that of `hop mode`)")
	c.Flags().StringVar(&o.Name, "name", "", "name for this machine")
	c.Flags().StringVar(&o.Dir, "dir", "", "folder that agents may use (default ~/hop-workspace)")
	c.Flags().StringVar(&o.AuthorizedKeys, "authorized-keys", "", "SSH's list of allowed keys (default ~/.ssh/authorized_keys)")
	return c
}
