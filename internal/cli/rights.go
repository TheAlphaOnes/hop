package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
)

// tellOwn names the computers that a change for all did not reach.
func tellOwn(peer string) {
	s, err := machine.LoadState()
	if err != nil || peer != "" {
		return
	}
	for id, p := range s.Peers {
		if p.Grant != nil {
			fmt.Printf("%s (%s) has rights of its own: %s; change them with --for %s\n", p.Name, id, p.Grant, id)
		}
	}
}

func grantCommands() []*cobra.Command {
	var network, stay bool
	var peer string
	var limits machine.Limits
	mode := &cobra.Command{Use: "mode [read-only|sandbox|host]", Short: "Show or change what agents can do here", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			lower := false
			g, err := machine.ChangeGrant(peer, func(g *machine.Grant) error {
				if len(args) == 1 {
					switch args[0] {
					case machine.ModeRead:
						lower = true
					case machine.ModeSandbox, machine.ModeHost:
						if err := sandbox.Prove(); err != nil {
							return err
						}
						lower = args[0] == machine.ModeSandbox && g.Mode == machine.ModeHost
					default:
						return fmt.Errorf("unknown mode %q", args[0])
					}
					g.Mode = args[0]
				}
				if cmd.Flags().Changed("network") {
					lower = lower || !network && (g.Network || len(g.Hosts) > 0)
					g.Network, g.Hosts = network, nil
				}
				for flag, set := range map[string]func(){"max-sessions": func() { g.Limits.Sessions = limits.Sessions },
					"max-hours": func() { g.Limits.Hours = limits.Hours }, "max-output-mb": func() { g.Limits.OutputMB = limits.OutputMB }} {
					if cmd.Flags().Changed(flag) {
						set()
					}
				}
				return nil
			}, func(g *machine.Grant) error { // to take away means from everybody
				if len(args) == 1 && machine.Strength(args[0]) < machine.Strength(g.Mode) {
					g.Mode, lower = args[0], true
				}
				if cmd.Flags().Changed("network") && !network {
					lower = lower || g.Network || len(g.Hosts) > 0
					g.Network, g.Hosts = false, nil
				}
				return nil
			})
			if err != nil {
				return err
			}
			s, err := machine.LoadState()
			if err != nil {
				return err
			}
			fmt.Printf("mode: %s\nshared folder: %s\nlimits: %d sessions, %s and %d MB of output for each\n", g, s.Workspace,
				g.Limits.MaxSessions(), g.Limits.MaxTime(), g.Limits.MaxOutput()>>20)
			tellOwn(peer)
			if !lower || stay {
				return nil
			}
			// Less rights must also count for what runs already.
			return machine.StopAll(peer)
		}}
	mode.Flags().BoolVar(&network, "network", false, "let sandboxed commands use the whole network, also that of your home and of this machine (see `hop network` for less)")
	mode.Flags().StringVar(&peer, "for", "", "only for one computer, by its id from `hop peers`")
	mode.Flags().BoolVar(&stay, "keep-running", false, "don't stop what runs already when you take rights away")
	mode.Flags().IntVar(&limits.Sessions, "max-sessions", 0, "how many sessions a computer can have at once")
	mode.Flags().IntVar(&limits.Hours, "max-hours", 0, "how long a session can run")
	mode.Flags().IntVar(&limits.OutputMB, "max-output-mb", 0, "how much a session can write to its output")

	allow := &cobra.Command{Use: "allow <program>", Short: "Let the sandbox start a program from your home folder, such as claude", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			folders, err := machine.ProgramFolders(args[0])
			if err != nil {
				return err
			}
			if len(folders) == 0 {
				fmt.Printf("%s works in the sandbox already\n", args[0])
				return nil
			}
			_, err = machine.ChangeGrant(peer, func(g *machine.Grant) error {
				for _, f := range folders {
					if !slices.Contains(g.Read, f) {
						g.Read = append(g.Read, f)
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Printf("The sandbox can now read, and never change:\n  %s\n", strings.Join(folders, "\n  "))
			fmt.Println("Your logins are not shared. `hop login` gives claude and codex a key that they can't see; for others, use `hop exec --env`.")
			return nil
		}}
	allow.Flags().StringVar(&peer, "for", "", "only for one computer, by its id from `hop peers`")

	disallow := &cobra.Command{Use: "disallow <folder>", Short: "Take a folder of hop allow back", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			_, err := machine.ChangeGrant(peer, func(g *machine.Grant) error {
				n := len(g.Read)
				if g.Read = slices.DeleteFunc(g.Read, func(p string) bool { return p == args[0] }); len(g.Read) == n {
					return errors.New("the sandbox can't read this folder; see `hop mode`")
				}
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "It counts for new sessions. `hop kill` stops those that run.")
			return nil
		}}
	disallow.Flags().StringVar(&peer, "for", "", "only for one computer, by its id from `hop peers`")
	return []*cobra.Command{mode, allow, disallow}
}
