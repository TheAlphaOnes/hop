package cli

import (
	"cmp"
	"context"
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
	var o client.InviteOptions
	var asJSON bool
	c := &cobra.Command{Use: "add [<code>|<user>@<server>]", Short: "Add a machine: with its code, or with your SSH login", Args: cobra.ArbitraryArgs,
		Long:    "Add a machine, in one of two ways:\n\n  hop add hop_...        with the code that `hop share` prints on it\n  hop add root@server    with your SSH login: hop installs itself there and shares the machine.\n                         After this, it uses a key of its own that can only start hop",
		Example: "  hop add --name box hop_...\n  hop add --mode full root@203.0.113.5\n  hop add myserver           a name from ~/.ssh/config",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 && inTerminal() {
				return leaving(guidedAdd(cmd.Context(), newLines()))
			}
			if len(args) == 0 {
				return errors.New("give the code that `hop share` prints, or a login such as root@server")
			}
			var l *lines
			if inTerminal() && !asJSON {
				l = newLines()
			}
			name, err := addAny(cmd.Context(), l, strings.Join(args, ""), o)
			if err != nil {
				return leaving(err)
			}
			if asJSON {
				return printJSON(map[string]string{"name": name})
			}
			fmt.Printf("Connected to %s. It stays connected.\n\nTry it:                hop run %s \"uname -a\"\nLet your agents in:    hop setup\n", name, name)
			return nil
		}}
	c.Flags().StringVar(&o.Name, "name", "", "name for the machine here (default: asks, or takes that of the machine)")
	c.Flags().StringVar(&o.Mode, "mode", "", "with a login: what this computer may do there: full, sandbox, host or read-only")
	c.Flags().IntVar(&o.Port, "port", 0, "with a login: port of SSH (default that of your SSH settings)")
	jsonFlag(c, &asJSON)
	return c
}

// addAny takes a code or a login. It asks for what is missing if there is somebody
// to ask, which l says.
func addAny(ctx context.Context, l *lines, text string, o client.InviteOptions) (string, error) {
	if client.IsDestination(text) {
		if o.Name != "" { // before anything happens on the machine
			if err := client.CheckNewName(o.Name); err != nil {
				return "", err
			}
		}
		if o.Ask = l != nil; o.Ask && o.Mode == "" {
			modes := []string{"full", "sandbox", "read-only"}
			n, err := l.choose("What may agents do on this machine?", 0,
				"Everything that this login can, without asking. For a server that is theirs", "Work in a sandbox that can change only one folder", "Only look")
			if err != nil {
				return "", err
			}
			o.Mode = modes[n]
			fmt.Println()
		}
		fmt.Fprintf(os.Stderr, "Logging in to %s ...\n", text)
		code, err := client.Invite(ctx, text, o)
		if err != nil {
			return "", err
		}
		text = code.String()
	} else if o.Mode != "" || o.Port != 0 {
		return "", errors.New("--mode and --port are for a login; a code has them in it already")
	}
	if o.Name == "" && l != nil {
		var err error
		if o.Name, err = askName(l, text); err != nil {
			return "", err
		}
	}
	return client.AddMachine(ctx, text, o.Name)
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
	fmt.Fprintln(os.Stderr, "No machines yet. Add one with `hop add root@server`, or run `hop share` on it.")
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
