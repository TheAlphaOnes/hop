//go:build linux || darwin

package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/session"
)

// This file has the commands of a computer that is controlled. hop has a sandbox
// for Linux and macOS only.

// runInSandbox is for the processes that hop starts to make a sandbox. They
// come before all else, because in there hop has no folder of its own.
func runInSandbox() {
	if len(os.Args) < 2 {
		return
	}
	var err error
	switch os.Args[1] {
	case "wall":
		err = sandbox.RunWall()
	case "inside":
		err = sandbox.RunInside(os.Args[2:])
	default:
		return
	}
	fmt.Fprintln(os.Stderr, "hop:", err)
	os.Exit(127)
}

func machineCommands() []*cobra.Command {
	return append([]*cobra.Command{shareCommand(), modeCommand(), allowCommand(), disallowCommand(), loginCommand(), logoutCommand(), networkCommand(), configCommand(), serveCommand()},
		ownerCommands()...)
}

// otherMachineCommands are not in the help: other parts of hop start them.
func otherMachineCommands() []*cobra.Command {
	var pairID, peerID string
	gate := &cobra.Command{Use: "gate", Hidden: true, Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		if (pairID == "") == (peerID == "") {
			return errors.New("SSH starts this by itself")
		}
		machine.RunGate(pairID, peerID, os.Stdin, os.Stdout)
		return nil
	}}
	gate.Flags().StringVar(&pairID, "pair", "", "")
	gate.Flags().StringVar(&peerID, "peer", "", "")
	keeper := &cobra.Command{Use: "keeper", Hidden: true, Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return session.RunKeeper(args[0], os.Stdin) }}
	again := &cobra.Command{Use: "again", Hidden: true, Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return machine.StartAgain() }}
	return []*cobra.Command{gate, keeper, again}
}
