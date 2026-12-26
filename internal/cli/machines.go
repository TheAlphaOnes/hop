package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// addressCommand is for a machine that moved. Its key stays the same, so a wrong
// address can't lead to somebody else.
func addressCommand() *cobra.Command {
	return &cobra.Command{Use: "address <machine> <address[:port]>", Short: "Tell hop that a machine has a new address", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			address, port := args[1], 0
			if h, p, err := net.SplitHostPort(address); err == nil {
				if port, err = strconv.Atoi(p); err != nil || port < 1 || port > 65535 {
					return fmt.Errorf("bad port %q", p)
				}
				address = h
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

func renameCommand() *cobra.Command {
	return &cobra.Command{Use: "rename <machine> <new name>", Short: "Give a machine another name", Args: cobra.ExactArgs(2),
		Example: "  hop rename localhost phone",
		RunE: func(_ *cobra.Command, args []string) error {
			err := client.RenameMachine(args[0], args[1])
			if err == nil {
				fmt.Printf("%s is called %s now\n", args[0], args[1])
			}
			return err
		}}
}

// askName lets the user choose the name of a new machine. Enter takes the one
// that the machine has.
func askName(l *lines, code string) (string, error) {
	c, err := keys.ParseCode(code)
	if err != nil {
		return "", err
	}
	for {
		name, err := l.ask(fmt.Sprintf("Name for this machine [%s]: ", c.Name))
		if err != nil {
			return "", err
		}
		name = cmp.Or(name, c.Name)
		if err := client.CheckNewName(name); err != nil {
			fmt.Println(proto.Printable(err.Error()))
			continue
		}
		return name, nil
	}
}

func addCommand() *cobra.Command {
	var name string
	c := &cobra.Command{Use: "add [code]", Short: "Add a machine with its code",
		Example: "  hop add hop_...     the code is from `hop share` on the machine", Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 && inTerminal() {
				return leaving(guidedAdd(cmd.Context(), newLines()))
			}
			if len(args) == 0 {
				return errors.New("give the code that `hop share` prints: hop add hop_...")
			}
			code := strings.Join(args, "")
			if name == "" && inTerminal() {
				var err error
				if name, err = askName(newLines(), code); err != nil {
					return leaving(err)
				}
			}
			n, err := client.AddMachine(cmd.Context(), code, name)
			if err != nil {
				return err
			}
			fmt.Printf("Connected to %s. It stays connected; you never need this code again.\n\nTry it:              hop run %s \"uname -a\"\nAdd to Claude Code:  claude mcp add --scope user hop -- hop mcp && hop skill claude\nAdd to Codex:        codex mcp add hop -- hop mcp && hop skill codex\n", n, n)
			return nil
		}}
	c.Flags().StringVar(&name, "name", "", "name for the machine here (default: asks, or takes that of the machine)")
	return c
}

func listCommand() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "list", Aliases: []string{"ls"}, Short: "List your machines", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			list, err := client.MachineList()
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(list)
			}
			if len(list) == 0 {
				sayNoMachines()
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, m := range list {
				fmt.Fprintf(w, "%s\t%s@%s:%d\n", m.Name, m.User, m.Address, m.Port)
			}
			return w.Flush()
		}}
	jsonFlag(c, &asJSON)
	return c
}

// jsonFlag is for agents and scripts, so that none has to read text for people.
func jsonFlag(c *cobra.Command, on *bool) {
	c.Flags().BoolVar(on, "json", false, "print JSON, for programs")
}

func printJSON(v any) error {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

// sayNoMachines goes to the error output, so that scripts still see an empty list.
func sayNoMachines() {
	fmt.Fprintln(os.Stderr, "No machines yet. Run `hop share` on one, and paste here what it prints.")
}

func infoCommand() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "info <machine>", Short: "Show how a machine is doing",
		Example: "  hop info box", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var i proto.Info
			if err := client.AskMachine(cmd.Context(), args[0], proto.Request{Op: "info"}, &i); err != nil {
				return err
			}
			if asJSON {
				return printJSON(i)
			}
			fmt.Println(proto.Printable(i.String()))
			return nil
		}}
	jsonFlag(c, &asJSON)
	return c
}

func removeCommand() *cobra.Command {
	var force bool
	c := &cobra.Command{Use: "remove <machine>", Aliases: []string{"rm"}, Short: "Remove a machine and its access", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := client.RemoveMachine(cmd.Context(), args[0], force)
			if err == nil {
				fmt.Println("Removed", args[0])
			}
			return err
		}}
	c.Flags().BoolVar(&force, "force", false, "remove it here even if the machine doesn't answer")
	return c
}
