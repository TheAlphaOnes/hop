//go:build linux || darwin

package cli

import (
	"cmp"
	"context"
	"fmt"
	"strings"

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
func share(o machine.ShareOptions, asJSON bool) (keys.Code, error) {
	code, err := machine.Share(o)
	if err != nil {
		return code, err
	}
	s, err := machine.LoadState()
	if err != nil {
		return code, err
	}
	if asJSON {
		autostart := false
		if code.Via == keys.Direct {
			_, err := machine.Autostart(o.Listen)
			autostart = err == nil
		}
		return code, printJSON(map[string]any{"code": code.String(), "id": code.ID, "name": code.Name, "address": code.Address, "port": code.Port, "also": code.Also,
			"via": cmp.Or(code.Via, "ssh"), "mode": cmp.Or(o.Mode, s.Mode), "folder": s.Workspace, "seconds": int(o.Life.Seconds()), "autostart": autostart})
	}
	way := "SSH"
	if code.Via == keys.Direct {
		way = "direct, without SSH"
	}
	mode := s.Mode
	if o.Mode != "" {
		mode = o.Mode + " (only for who uses this code)"
	}
	addresses := []string{code.Address}
	for _, a := range code.Also {
		host, _, _ := keys.SplitAddress(a) // the code was checked
		addresses = append(addresses, host)
	}
	fmt.Printf("Reachable at:  %s (port %d, %s)\nMode:          %s\nShared folder: %s\n", strings.Join(addresses, ", "), code.Port, way, mode, s.Workspace)
	tellSandbox(cmp.Or(o.Mode, s.Mode))
	if code.Via == keys.Direct {
		fmt.Println("hop listens in the background now, until `hop serve --stop`.")
		if !machine.AnswersQUIC(context.Background(), o.Listen) {
			fmt.Println("It does not answer over UDP, so there is no QUIC, only TCP. An older hop may still run: `hop serve --stop`, then share again.")
		}
		tellAutostart(machine.Autostart(o.Listen))
	}
	fmt.Printf("\nPaste this on your agent's computer. The code works once, within %d minutes, so keep it\nprivate. The connection that it makes never expires:\n\n  hop add %s\n\n", int(o.Life.Minutes()), code)
	return code, nil
}

func shareCommand() *cobra.Command {
	var o machine.ShareOptions
	var asJSON bool
	c := &cobra.Command{Use: "share", Short: "Let another computer in, with a one-time code",
		Example: "  hop share --direct                 without SSH, for home, Tailscale and containers\n  hop share --direct=false           over the SSH server of this machine\n  hop share                          asks for all of this\n  hop share --direct --mode full     a server that is all for agents: no sandbox, no questions", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().NFlag() == 0 && inTerminal() {
				return guidedShare(cmd.Context(), newLines())
			}
			if err := o.Fill(cmd.Flags().Changed("direct")); err != nil {
				return err
			}
			_, err := share(o, asJSON)
			return err
		}}
	jsonFlag(c, &asJSON)
	c.Flags().StringVar(&o.Address, "address", "", "IP, domain or Tailscale name, or several with commas (found by itself)")
	c.Flags().IntVar(&o.Port, "port", 0, "port of SSH, or of hop with --direct (default from hop config)")
	c.Flags().BoolVar(&o.Direct, "direct", false, "without SSH: hop itself listens, and lets in only paired computers")
	c.Flags().StringVar(&o.Mode, "mode", "", "rights of the computer that uses this code: read-only, sandbox, host, or full (default that of `hop mode`)")
	c.Flags().StringVar(&o.Name, "name", "", "name for this machine")
	c.Flags().BoolVar(&o.Link, "link", false, "for hop link: at most the rights of the computer that asks, and only as long as it has access")
	c.Flags().StringVar(&o.Dir, "dir", "", "folder that agents may use (default ~/hop-workspace)")
	c.Flags().StringVar(&o.AuthorizedKeys, "authorized-keys", "", "SSH's list of allowed keys (default ~/.ssh/authorized_keys)")
	return c
}
