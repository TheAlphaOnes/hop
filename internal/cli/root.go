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
	"syscall"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/api"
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
	if len(os.Args) > 1 && (os.Args[1] == "inside" || os.Args[1] == "wall") { // before hop makes its folder
		var err error
		if os.Args[1] == "wall" {
			err = sandbox.RunWall()
		} else {
			err = sandbox.RunInside(os.Args[2:])
		}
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
	add := func(group string, all ...*cobra.Command) {
		for _, c := range all {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add("machine", shareCommand(), modeCommand(), allowCommand(), disallowCommand(), loginCommand(), logoutCommand(), networkCommand(), serveCommand())
	add("machine", ownerCommands()...)
	add("agent", addCommand(), listCommand(), addressCommand(), infoCommand(), removeCommand(), agentCommand(), gitCommand())
	add("agent", jobCommands()...)
	root.AddCommand(configCommand())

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
