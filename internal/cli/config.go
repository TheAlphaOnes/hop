//go:build linux || darwin

package cli

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/notify"
)

// followAutostart makes a changed setting count at once.
func followAutostart() error {
	set, err := machine.LoadSettings()
	if err != nil {
		return err
	}
	if set.Get("autostart") == "off" {
		return machine.NoAutostart()
	}
	free, err := machine.Serving()
	if err != nil {
		return err
	}
	if free != nil {
		return free.Close() // `hop share --direct` does it
	}
	tellAutostart(machine.Autostart(set.Get("listen")))
	return nil
}

func configCommand() *cobra.Command {
	var reset, asJSON bool
	c := &cobra.Command{Use: "config [setting] [value]", Short: "Show or change the settings of hop", Args: cobra.MaximumNArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if reset && len(args) != 1 {
				return errors.New("name one setting to reset")
			}
			if reset || len(args) == 2 {
				var err error
				if reset {
					err = machine.ResetSetting(args[0])
				} else {
					err = machine.ChangeSetting(args[0], args[1])
				}
				if err != nil {
					return err
				}
				if args[0] == "autostart" {
					if err := followAutostart(); err != nil {
						return err
					}
				}
				if args[0] == "notify" && !reset && args[1] != "" {
					if err := notify.Send(args[1], "hop can reach you here"); err != nil {
						return fmt.Errorf("saved, but a first notice did not arrive: %w", err)
					}
					fmt.Fprintln(os.Stderr, "Sent a first notice. See that it arrived.")
				}
				if args[0] == "listen" {
					fmt.Fprintln(os.Stderr, "It counts from the next `hop serve`. Computers that are paired already need the new port too: `hop address`.")
				}
			}
			all, err := machine.LoadSettings()
			if err != nil {
				return err
			}
			if asJSON {
				values := map[string]string{}
				for _, s := range machine.SettingList {
					values[s.Name] = all.Get(s.Name)
				}
				return printJSON(values)
			}
			if len(args) > 0 {
				s, err := machine.FindSetting(args[0])
				if err != nil {
					return err
				}
				fmt.Println(all.Get(s.Name))
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, s := range machine.SettingList {
				v := all.Get(s.Name)
				if v == "" {
					v = "-"
				}
				if _, changed := all[s.Name]; changed {
					v += " *"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", s.Name, v, s.Help)
			}
			if err := w.Flush(); err != nil {
				return err
			}
			fmt.Printf("\n* changed by you. Rights and limits are in `hop mode`.\n")
			return nil
		}}
	jsonFlag(c, &asJSON)
	c.Flags().BoolVar(&reset, "reset", false, "back to the standard")
	return c
}
