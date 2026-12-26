//go:build linux || darwin

package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/proto"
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

// forPeer adds the flag of all commands that can change only one computer.
func forPeer(c *cobra.Command, peer *string) {
	c.Flags().StringVar(peer, "for", "", "only for one computer, by its id from `hop peers`")
}

// stayFlag adds the flag of all commands that can take rights away.
func stayFlag(c *cobra.Command, stay *bool) {
	c.Flags().BoolVar(stay, "keep-running", false, "don't stop what runs already when you take rights away")
}

// afterChange stops what runs, because less rights must also count for that.
func afterChange(peer string, less, stay bool) error {
	tellOwn(peer)
	if !less || stay {
		return nil
	}
	return machine.StopAll(peer)
}

// tellBuiltin says that there is a better sandbox to have.
func tellBuiltin() {
	if sandbox.Kind() == sandbox.Builtin && sandbox.Ready() == nil {
		fmt.Println("sandbox: the built-in one. Install bubblewrap for the better one; some programs need it")
	}
}

func modeCommand() *cobra.Command {
	var network, stay bool
	var peer string
	var limits machine.Limits
	c := &cobra.Command{Use: "mode [read-only|sandbox|host]", Short: "Show or change what agents can do here", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var change machine.Change
			if len(args) == 1 {
				change.Mode = &args[0]
			}
			if cmd.Flags().Changed("network") {
				change.Network = &machine.Network{All: network}
			}
			if cmd.Flags().Changed("max-sessions") {
				change.Sessions = &limits.Sessions
			}
			if cmd.Flags().Changed("max-hours") {
				change.Hours = &limits.Hours
			}
			if cmd.Flags().Changed("max-output-mb") {
				change.OutputMB = &limits.OutputMB
			}
			g, less, err := machine.ChangeRights(peer, change)
			if err != nil {
				return err
			}
			s, err := machine.LoadState()
			if err != nil {
				return err
			}
			fmt.Printf("mode: %s\nshared folder: %s\nlimits: %d sessions, %s and %d MB of output for each\n", g, s.Workspace,
				g.Limits.MaxSessions(), g.Limits.MaxTime(), g.Limits.MaxOutput()>>20)
			tellBuiltin()
			return afterChange(peer, less, stay)
		}}
	forPeer(c, &peer)
	stayFlag(c, &stay)
	c.Flags().BoolVar(&network, "network", false, "let sandboxed commands use the whole network, also that of your home and of this machine (see `hop network` for less)")
	c.Flags().IntVar(&limits.Sessions, "max-sessions", 0, "how many sessions a computer can have at once")
	c.Flags().IntVar(&limits.Hours, "max-hours", 0, "how long a session can run")
	c.Flags().IntVar(&limits.OutputMB, "max-output-mb", 0, "how much a session can write to its output")
	return c
}

func networkCommand() *cobra.Command {
	var stay bool
	var peer string
	c := &cobra.Command{Use: "network [off|all|<host>...]", Short: "Show or change what the sandbox can reach",
		Long: "Without network, a sandbox reaches nothing, except the model of an agent with a login.\n\n  hop network github.com '*.npmjs.org'    only these, on the ports 80 and 443\n  hop network 192.168.1.20:8080           an address at home needs its number\n  hop network all                         everything, also your home network\n  hop network off",
		RunE: func(_ *cobra.Command, args []string) error {
			var change machine.Change
			if len(args) > 0 {
				n, err := machine.ParseNetwork(args)
				if err != nil {
					return err
				}
				change.Network = &n
			}
			g, less, err := machine.ChangeRights(peer, change)
			if err != nil {
				return err
			}
			fmt.Println("network:", proto.DescribeNetwork(g.Network, g.Hosts))
			return afterChange(peer, less, stay)
		}}
	forPeer(c, &peer)
	stayFlag(c, &stay)
	return c
}

func allowCommand() *cobra.Command {
	var peer string
	c := &cobra.Command{Use: "allow <program>", Short: "Let the sandbox start a program from your home folder, such as claude", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			folders, err := machine.ProgramFolders(args[0])
			if err != nil {
				return err
			}
			if len(folders) == 0 {
				fmt.Printf("%s works in the sandbox already\n", args[0])
				return nil
			}
			if err := machine.AllowFolders(peer, folders); err != nil {
				return err
			}
			fmt.Printf("The sandbox can now read, and never change:\n  %s\n", strings.Join(folders, "\n  "))
			fmt.Println("Your logins are not shared. `hop login` gives claude and codex a key that they can't see; for others, use `hop exec --env`.")
			return nil
		}}
	forPeer(c, &peer)
	return c
}

func disallowCommand() *cobra.Command {
	var peer string
	c := &cobra.Command{Use: "disallow <folder>", Short: "Take a folder of hop allow back", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := machine.DisallowFolder(peer, args[0]); err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "It counts for new sessions. `hop kill` stops those that run.")
			return nil
		}}
	forPeer(c, &peer)
	return c
}
