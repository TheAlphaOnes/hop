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

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TheAlphaOnes/hop/internal/api"
	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/mcpserver"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

// Main runs the command line, and ends the program when something fails.
func Main() {
	runInSandbox()
	root := rootCommand()
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == client.GitHelper { // git gives a name and an address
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
	root := &cobra.Command{Use: "hop", Short: "Let your agents work on your other computers",
		Long: `hop lets your coding agents work on your other computers.

Alone, hop asks what you want to do. Or get started with:
  hop add root@server       connects a server that you can log in to with SSH
  hop run <machine> "ls"    that's it
  hop setup                 lets Claude Code, Codex and others use it

For any other machine: hop share --direct there, and hop add <code> here.`, Version: proto.Hop,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if inTerminal() {
				return menu(cmd.Context())
			}
			return cmd.Help()
		},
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
	root.AddGroup(&cobra.Group{ID: "work", Title: "Work on your machines:"},
		&cobra.Group{ID: "agent", Title: "Manage your machines:"},
		&cobra.Group{ID: "machine", Title: "On the machine that is controlled:"},
		&cobra.Group{ID: "program", Title: "For agents and programs:"})
	add := func(group string, all ...*cobra.Command) {
		for _, c := range all {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add("machine", machineCommands()...)
	add("agent", addCommand(), listCommand(), statusCommand(), renameCommand(), addressCommand(), linkCommand(), infoCommand(), removeCommand(), updateCommand())
	add("work", jobCommands()...)
	add("work", shellCommand(), terminalCommand(), copyCommand(), filesCommand(), portsCommand(), openCommand(), agentCommand(), gitCommand(), watchCommand())

	add("program", setupCommand(), skillCommand())
	add("program", &cobra.Command{Use: "mcp", Short: "Serve the machines to an agent (the agent starts this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return mcpserver.Serve(cmd.Context()) }})
	add("program", &cobra.Command{Use: "api", Short: "Serve one request to a program (the SDKs start this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api.Serve(cmd.Context(), os.Stdin, os.Stdout)
			return nil
		}})

	root.AddCommand(otherMachineCommands()...)
	root.AddCommand(&cobra.Command{Use: "git-remote", Hidden: true, Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error { return serveGit(args[1]) }})
	root.AddCommand(&cobra.Command{Use: "hold", Hidden: true, Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return client.Hold(cmd.Context(), args[0], args[1], args[2])
		}})
	explainArguments(root)
	return root
}

// explainArguments shows how a command is used when its arguments are wrong,
// because "requires at least 2 arg(s)" helps nobody.
func explainArguments(c *cobra.Command) {
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		f.Usage = strings.ReplaceAll(f.Usage, "`", "'") // in backticks, it would be taken for the name of the value
	})
	if check := c.Args; check != nil && !c.Hidden {
		c.Args = func(c *cobra.Command, args []string) error {
			err := check(c, args)
			if err == nil {
				return nil
			}
			help := "usage: " + c.UseLine()
			if c.Example != "" {
				help += "\n\nfor example:\n" + c.Example
			}
			return errors.New(help)
		}
	}
	for _, sub := range c.Commands() {
		explainArguments(sub)
	}
}
