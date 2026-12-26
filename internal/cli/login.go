package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// readSecret asks without showing it, or takes it from a pipe.
func readSecret(ask string) (string, error) {
	var b []byte
	var err error
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, ask)
		b, err = term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
	} else {
		b, err = io.ReadAll(io.LimitReader(os.Stdin, 16<<10))
	}
	key := strings.TrimSpace(string(b))
	if err == nil && (key == "" || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' })) {
		err = errors.New("this is not a key")
	}
	return key, err
}

func loginCommands() []*cobra.Command {
	var peer, gateway string
	login := &cobra.Command{Use: "login <claude|codex>", Short: "Let agents here use your key, without seeing it", Args: cobra.ExactArgs(1),
		Long: "Keeps a key for a coding agent on this machine, and lets the sandbox start that agent.\nThe agent never sees the key: hop adds it outside of the sandbox, and only for requests to its model.",
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if _, known := agents.All[name]; !known {
				return fmt.Errorf("hop knows %s", strings.Join(agents.Names(), " and "))
			}
			folders, err := machine.ProgramFolders(name)
			if err != nil {
				return err
			}
			if gateway != "" && !strings.HasPrefix(gateway, "https://") && !strings.HasPrefix(gateway, "http://") {
				return errors.New("the address must begin with https://")
			}
			ask := "API key: "
			if name == "claude" {
				ask = "API key, or the token of `claude setup-token`: "
			}
			key, err := readSecret(ask)
			if err != nil {
				return err
			}
			if err := agents.UpdateLogins(func(all map[string]agents.Login) { all[name] = agents.Login{Key: key, URL: gateway} }); err != nil {
				return err
			}
			if _, err := machine.ChangeGrant(peer, func(g *machine.Grant) error {
				g.Logins, g.Read = store.Union(g.Logins, name), store.Union(g.Read, folders...)
				return nil
			}); err != nil {
				return err
			}
			fmt.Printf("Agents can use %s now, and can't see the key. They can spend with it, so set a limit at the provider.\n", name)
			return nil
		}}
	login.Flags().StringVar(&peer, "for", "", "only for one computer, by its id from `hop peers`")
	login.Flags().StringVar(&gateway, "url", "", "address of a gateway to use in place of the provider")
	logout := &cobra.Command{Use: "logout <claude|codex>", Short: "Delete a key of hop login", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := agents.UpdateLogins(func(all map[string]agents.Login) { delete(all, args[0]) }); err != nil {
				return err
			}
			// Also the right to it, so that a new login is not for everybody again.
			_, err := machine.ChangeGrant("", dropLogin(args[0]), dropLogin(args[0]))
			return err
		}}

	var stay bool
	var netPeer string
	network := &cobra.Command{Use: "network [off|all|<host>...]", Short: "Show or change what the sandbox can reach",
		Long: "Without network, a sandbox reaches nothing, except the model of an agent with a login.\n\n  hop network github.com '*.npmjs.org'    only these, on the ports 80 and 443\n  hop network 192.168.1.20:8080           an address at home needs its number\n  hop network all                         everything, also your home network\n  hop network off",
		RunE: func(_ *cobra.Command, args []string) error {
			lower := false
			g, err := machine.ChangeGrant(netPeer, func(g *machine.Grant) error {
				if len(args) == 0 {
					return nil
				}
				all, hosts := false, []string(nil)
				switch args[0] {
				case "all":
					all = true
				case "off":
				default:
					for _, a := range args {
						h, err := sandbox.CleanHost(a)
						if err != nil {
							return err
						}
						hosts = store.Union(hosts, h)
					}
				}
				if (all || args[0] == "off") && len(args) > 1 {
					return fmt.Errorf("%q stands alone", args[0])
				}
				gone := slices.ContainsFunc(g.Hosts, func(h string) bool { return !slices.Contains(hosts, h) })
				lower = !all && (g.Network || gone)
				g.Network, g.Hosts = all, hosts
				return nil
			}, func(g *machine.Grant) error {
				if len(args) == 1 && args[0] == "off" {
					lower = lower || g.Network || len(g.Hosts) > 0
					g.Network, g.Hosts = false, nil
				}
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Println("network:", proto.DescribeNetwork(g.Network, g.Hosts))
			tellOwn(netPeer)
			if !lower || stay {
				return nil
			}
			return machine.StopAll(netPeer)
		}}
	network.Flags().StringVar(&netPeer, "for", "", "only for one computer, by its id from `hop peers`")
	network.Flags().BoolVar(&stay, "keep-running", false, "don't stop what runs already when you take rights away")
	return []*cobra.Command{login, logout, network}
}

func dropLogin(name string) func(*machine.Grant) error {
	return func(g *machine.Grant) error {
		g.Logins = slices.DeleteFunc(slices.Clone(g.Logins), func(l string) bool { return l == name })
		return nil
	}
}
