//go:build linux || darwin

package cli

import (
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

func shareCommand() *cobra.Command {
	var o machine.ShareOptions
	c := &cobra.Command{Use: "share", Short: "Make a one-time code for this machine", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := o.Fill(cmd.Flags().Changed("direct")); err != nil {
				return err
			}
			code, err := machine.Share(o)
			if err != nil {
				return err
			}
			s, err := machine.LoadState()
			if err != nil {
				return err
			}
			way := "SSH"
			if code.Via == keys.Direct {
				way = "direct, without SSH"
			}
			fmt.Printf("Reachable at:  %s (port %d, %s)\nMode:          %s\nShared folder: %s\n", code.Address, code.Port, way, s.Mode, s.Workspace)
			tellBuiltin()
			fmt.Printf("\nPaste this on your agent's computer. It works once, for %d minutes, so keep it private:\n\n  hop add %s\n\n", int(o.Life.Minutes()), code)
			if code.Via == keys.Direct {
				fmt.Println("hop listens in the background now, until `hop serve --stop`.")
				tellAutostart(machine.Autostart(o.Listen))
			}
			return nil
		}}
	c.Flags().StringVar(&o.Address, "address", "", "IP, domain or Tailscale name (found by itself)")
	c.Flags().IntVar(&o.Port, "port", 0, "port of SSH, or of hop with --direct (default from hop config)")
	c.Flags().BoolVar(&o.Direct, "direct", false, "without SSH: hop itself listens, and lets in only paired computers")
	c.Flags().StringVar(&o.Name, "name", "", "name for this machine")
	c.Flags().StringVar(&o.Dir, "dir", "", "folder that agents may use (default ~/hop-workspace)")
	c.Flags().StringVar(&o.AuthorizedKeys, "authorized-keys", "", "SSH's list of allowed keys (default ~/.ssh/authorized_keys)")
	return c
}
