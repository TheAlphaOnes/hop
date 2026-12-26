// Package cli has the commands of hop, and what people see of them. Rules belong
// to the packages below it.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/api"
	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/mcpserver"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/session"
	"github.com/TheAlphaOnes/hop/internal/store"
)

type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

// Main runs the command line, and ends the program when something fails.
func Main() {
	if len(os.Args) > 1 && os.Args[1] == "inside" { // before hop makes its folder
		err := sandbox.RunInside(os.Args[2:])
		fmt.Fprintln(os.Stderr, "hop:", err)
		os.Exit(127)
	}
	root := rootCommand()
	if filepath.Base(os.Args[0]) == gitHelper { // git gives a name and an address
		root.SetArgs(append([]string{"git-remote"}, os.Args[1:]...))
	}
	err := root.Execute()
	var code exitCode
	if errors.As(err, &code) {
		os.Exit(int(code))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hop:", proto.Printable(err.Error()))
		os.Exit(1)
	}
}

func rootCommand() *cobra.Command {
	root := &cobra.Command{Use: "hop", Short: "Let your agents work on your other computers", Version: proto.Hop,
		SilenceUsage: true, SilenceErrors: true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			if store.Home == "" {
				store.Home = os.Getenv("HOP_HOME")
			}
			if store.Home == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				store.Home = filepath.Join(home, ".hop")
			}
			var err error
			if store.Home, err = filepath.Abs(store.Home); err != nil {
				return err
			}
			if err := os.MkdirAll(store.Home, 0o700); err != nil {
				return err
			}
			store.Home, err = filepath.EvalSymlinks(store.Home)
			return err
		}}
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	root.SetContext(ctx)
	root.PersistentFlags().StringVar(&store.Home, "home", "", "folder for hop's own files (default $HOP_HOME or ~/.hop)")
	root.AddGroup(&cobra.Group{ID: "agent", Title: "On the computer with your agent:"},
		&cobra.Group{ID: "machine", Title: "On the machine to control:"})
	add := func(group string, c *cobra.Command) *cobra.Command { c.GroupID = group; root.AddCommand(c); return c }

	var o machine.ShareOptions
	c := add("machine", &cobra.Command{Use: "share", Short: "Make a one-time code for this machine", Args: cobra.NoArgs,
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
			fmt.Printf("Reachable at:  %s (port %d, %s)\nMode:          %s\nShared folder: %s\n\n", code.Address, code.Port, way, s.Mode, s.Workspace)
			fmt.Printf("Paste this on your agent's computer. It works once, for %d minutes, so keep it private:\n\n  hop add %s\n\n", int(o.Life.Minutes()), code)
			if code.Via == keys.Direct {
				fmt.Printf("hop listens in the background now. After a restart of this machine, run: hop serve\n")
			}
			return nil
		}})
	c.Flags().StringVar(&o.Address, "address", "", "IP, domain or Tailscale name (found by itself)")
	c.Flags().IntVar(&o.Port, "port", 0, "port of SSH, or of hop with --direct (default from hop config)")
	c.Flags().BoolVar(&o.Direct, "direct", false, "without SSH: hop itself listens, and lets in only paired computers")
	c.Flags().StringVar(&o.Name, "name", "", "name for this machine")
	c.Flags().StringVar(&o.Dir, "dir", "", "folder that agents may use (default ~/hop-workspace)")
	c.Flags().StringVar(&o.AuthorizedKeys, "authorized-keys", "", "SSH's list of allowed keys (default ~/.ssh/authorized_keys)")

	for _, c := range append(grantCommands(), loginCommands()...) {
		add("machine", c)
	}
	add("machine", serveCommand())
	root.AddCommand(configCommand())
	add("machine", &cobra.Command{Use: "peers", Short: "List the computers that have access", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			s, err := machine.LoadState()
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for id, p := range s.Peers {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", id, p.Name, p.Added.Local().Format("2006-01-02 15:04"), s.GrantOf(id))
			}
			return w.Flush()
		}})
	add("machine", &cobra.Command{Use: "revoke <id>", Short: "Take access away from a computer", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return machine.Revoke(args[0]) }})
	add("machine", &cobra.Command{Use: "kill [id]", Short: "Stop what agents run here now: everything, or one job", Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 1 {
				return session.Stop(args[0])
			}
			return machine.StopAll("")
		}})
	add("machine", &cobra.Command{Use: "running", Short: "Show what agents run here now", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			all, err := session.All("")
			for _, r := range all {
				if r.Lives() {
					fmt.Println(proto.Printable(r.String()))
				}
			}
			return err
		}})
	add("machine", &cobra.Command{Use: "approve [id]", Short: "Show waiting commands, or approve one", Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return approve(args) }})
	add("machine", &cobra.Command{Use: "log", Short: "Show what agents did here", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return showLog() }})

	var name string
	c = add("agent", &cobra.Command{Use: "add <code>", Short: "Add a machine with its code", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := client.AddMachine(cmd.Context(), strings.Join(args, ""), name)
			if err != nil {
				return err
			}
			fmt.Printf("Connected to %s\n\nTry it:              hop run %s \"uname -a\"\nAdd to Claude Code:  claude mcp add --scope user hop -- hop mcp\nAdd to Codex:        codex mcp add hop -- hop mcp\n", n, n)
			return nil
		}})
	c.Flags().StringVar(&name, "name", "", "another name for the machine")
	add("agent", &cobra.Command{Use: "list", Short: "List your machines", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			list, err := client.MachineList()
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, m := range list {
				fmt.Fprintf(w, "%s\t%s@%s:%d\n", m.Name, m.User, m.Address, m.Port)
			}
			return w.Flush()
		}})
	add("agent", addressCommand())
	for _, c := range jobCommands() {
		add("agent", c)
	}
	add("agent", agentCommand())
	add("agent", gitCommand())
	add("agent", &cobra.Command{Use: "info <machine>", Short: "Show how a machine is doing", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var i proto.Info
			if err := client.AskMachine(cmd.Context(), args[0], proto.Request{Op: "info"}, &i); err != nil {
				return err
			}
			fmt.Println(proto.Printable(i.String()))
			return nil
		}})
	var force bool
	c = add("agent", &cobra.Command{Use: "remove <machine>", Short: "Remove a machine and its access", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return client.RemoveMachine(cmd.Context(), args[0], force)
		}})
	c.Flags().BoolVar(&force, "force", false, "remove it here even if the machine doesn't answer")
	add("agent", &cobra.Command{Use: "mcp", Short: "Serve the machines to an agent (the agent starts this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return mcpserver.Serve(cmd.Context()) }})
	add("agent", &cobra.Command{Use: "api", Short: "Serve one request to a program (the SDKs start this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api.Serve(cmd.Context(), os.Stdin, os.Stdout)
			return nil
		}})

	var pairID, peerID string
	g := &cobra.Command{Use: "gate", Hidden: true, Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		if (pairID == "") == (peerID == "") {
			return errors.New("SSH starts this by itself")
		}
		machine.RunGate(pairID, peerID, os.Stdin, os.Stdout)
		return nil
	}}
	g.Flags().StringVar(&pairID, "pair", "", "")
	g.Flags().StringVar(&peerID, "peer", "", "")
	root.AddCommand(g)
	root.AddCommand(&cobra.Command{Use: "git-remote", Hidden: true, Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error { return serveGit(args[1]) }})
	root.AddCommand(&cobra.Command{Use: "keeper", Hidden: true, Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return session.RunKeeper(args[0], os.Stdin) }})
	return root
}
