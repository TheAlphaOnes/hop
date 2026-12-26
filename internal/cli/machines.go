package cli

import (
	"fmt"
	"net"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// addressCommand is for a machine that moved. Its key stays the same, so a wrong
// address can't lead to somebody else.
func addressCommand() *cobra.Command {
	return &cobra.Command{Use: "address <machine> <address[:port]>", Short: "Tell hop that a machine has a new address", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			address, port := args[1], 0
			if h, p, err := net.SplitHostPort(address); err == nil {
				if err := machine.Between(1, 65535)(p); err != nil {
					return err
				}
				address = h
				port, _ = strconv.Atoi(p)
			}
			if !keys.AddrRe.MatchString(address) {
				return fmt.Errorf("bad address %q", address)
			}
			err := client.UpdateMachines(func(all map[string]client.Machine) error {
				m, ok := all[args[0]]
				if !ok {
					return proto.NewProblem(proto.NotFound, "there is no machine %q; see `hop list`", args[0])
				}
				m.Address = address
				if port != 0 {
					m.Port = port
				}
				all[args[0]] = m
				return nil
			})
			if err != nil {
				return err
			}
			if err := client.AskMachine(cmd.Context(), args[0], proto.Request{Op: "info"}, nil); err != nil {
				return fmt.Errorf("saved, but it doesn't answer there: %w", err)
			}
			fmt.Printf("%s answers there\n", args[0])
			return nil
		}}
}
