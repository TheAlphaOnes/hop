//go:build linux || darwin

package cli

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

func serveCommand() *cobra.Command {
	var listen string
	var stop bool
	c := &cobra.Command{Use: "serve", Short: "Let paired computers in without SSH (hop share --direct starts this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if stop {
				return machine.StopServing()
			}
			if listen == "" {
				set, err := machine.LoadSettings()
				if err != nil {
					return err
				}
				listen = set.Get("listen")
			} else if err := machine.CheckListen(listen); err != nil {
				return err
			}
			free, err := machine.Serving()
			if err != nil {
				return err
			}
			if free == nil {
				return errors.New("hop serve runs already; end it with `hop serve --stop`")
			}
			defer free.Close()
			if err := store.WriteAtomic(machine.ServePidPath(), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
				return err
			}
			return machine.ServeDirect(cmd.Context(), listen, func(a net.Addr, noQUIC error) {
				if noQUIC != nil {
					fmt.Printf("hop listens on %s, TCP only. Only paired computers get in.\n", a)
					fmt.Fprintf(os.Stderr, "hop: no QUIC, because UDP does not work there: %s\n", proto.Printable(noQUIC.Error()))
					return
				}
				fmt.Printf("hop listens on %s, TCP and UDP. Only paired computers get in.\n", a)
			})
		}}
	c.Flags().StringVar(&listen, "listen", "", "address and port (default from `hop config listen`)")
	c.Flags().BoolVar(&stop, "stop", false, "end the hop serve that runs, and don't start it after a restart. Jobs go on")
	return c
}
