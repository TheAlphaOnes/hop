package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

func portsCommand() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "ports <machine>", Short: "Show on which ports programs of a machine listen", Args: cobra.ExactArgs(1),
		Example: "  hop ports box\n  hop open box:3000",
		RunE: func(cmd *cobra.Command, args []string) error {
			ports, err := client.ListPorts(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(append([]proto.Port{}, ports...))
			}
			showPorts(os.Stdout, os.Stderr, args[0], ports)
			return nil
		}}
	jsonFlag(c, &asJSON)
	return c
}

func showPorts(out, notes io.Writer, machine string, ports []proto.Port) {
	if len(ports) == 0 {
		fmt.Fprintf(notes, "Nothing listens on %s.\n", machine)
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	for _, p := range ports {
		fmt.Fprintf(w, "%d\t%s\t%s\n", p.Port, p.Address, p.Program)
	}
	w.Flush()
}

// choosePort is for `hop open` without a port: a person is asked, and a script is
// told what there is.
func choosePort(cmd *cobra.Command, name string) (int, error) {
	ports, err := client.ListPorts(cmd.Context(), name)
	if err != nil {
		return 0, err
	}
	example := fmt.Sprintf("say which port, such as hop open %s:3000", name)
	if len(ports) == 0 {
		return 0, errors.New(example + "\nNothing listens there now.")
	}
	options := make([]string, len(ports))
	for i, p := range ports {
		options[i] = fmt.Sprint(p.Port)
		if p.Program != "" {
			options[i] += " (" + p.Program + ")"
		}
	}
	switch {
	case !inTerminal():
		return 0, fmt.Errorf("%s\n%s listens on: %s", example, name, strings.Join(options, ", "))
	case len(ports) == 1:
		return ports[0].Port, nil
	}
	n, err := newLines().choose("Which port?", 0, options...)
	if err != nil {
		return 0, err
	}
	return ports[n].Port, nil
}
