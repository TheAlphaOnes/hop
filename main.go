package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const version = "0.1.0"

type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	err := rootCommand().ExecuteContext(ctx)
	stop()
	var code exitCode
	if errors.As(err, &code) {
		os.Exit(int(code))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hop:", err)
		os.Exit(1)
	}
}

func rootCommand() *cobra.Command {
	root := &cobra.Command{Use: "hop", Short: "Let your agents work on your other computers", Version: version,
		SilenceUsage: true, SilenceErrors: true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			if hopHome == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				hopHome = filepath.Join(home, ".hop")
			}
			var err error
			if hopHome, err = filepath.Abs(hopHome); err != nil {
				return err
			}
			if err := os.MkdirAll(hopHome, 0o700); err != nil {
				return err
			}
			hopHome, err = filepath.EvalSymlinks(hopHome)
			return err
		}}
	root.PersistentFlags().StringVar(&hopHome, "home", "", "folder for hop's own files (default ~/.hop)")
	root.AddGroup(&cobra.Group{ID: "agent", Title: "On the computer with your agent:"},
		&cobra.Group{ID: "machine", Title: "On the machine to control:"})
	add := func(group string, c *cobra.Command) *cobra.Command { c.GroupID = group; root.AddCommand(c); return c }

	var o shareOptions
	c := add("machine", &cobra.Command{Use: "share", Short: "Make a one-time code for this machine", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			code, err := share(o)
			if err != nil {
				return err
			}
			s, err := loadState()
			if err != nil {
				return err
			}
			fmt.Printf("Reachable at:  %s (port %d)\nMode:          %s\nShared folder: %s\n\n", code.Address, code.Port, s.Mode, s.Workspace)
			fmt.Printf("Paste this on your agent's computer. It works once, for 10 minutes, so keep it private:\n\n  hop add %s\n\n", code)
			return nil
		}})
	c.Flags().StringVar(&o.Address, "address", "", "IP, domain or Tailscale name (found by itself)")
	c.Flags().IntVar(&o.Port, "port", 22, "SSH port")
	c.Flags().StringVar(&o.Name, "name", "", "name for this machine")
	c.Flags().StringVar(&o.Dir, "dir", "", "folder that agents may use (default ~/hop-workspace)")
	c.Flags().StringVar(&o.AuthorizedKeys, "authorized-keys", "", "SSH's list of allowed keys (default ~/.ssh/authorized_keys)")

	var network bool
	c = add("machine", &cobra.Command{Use: "mode [read-only|sandbox|host]", Short: "Show or change what agents can do here", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 || cmd.Flags().Changed("network") {
				err := updateState(func(s *State) error {
					if len(args) == 1 {
						switch args[0] {
						case ModeRead:
						case ModeSandbox, ModeHost:
							if err := sandboxReady(); err != nil {
								return err
							}
						default:
							return fmt.Errorf("unknown mode %q", args[0])
						}
						s.Mode = args[0]
					}
					if cmd.Flags().Changed("network") {
						s.Network = network
					}
					return nil
				})
				if err != nil {
					return err
				}
			}
			s, err := loadState()
			if err != nil {
				return err
			}
			fmt.Printf("mode: %s\nnetwork in sandbox: %t\nshared folder: %s\n", s.Mode, s.Network, s.Workspace)
			return nil
		}})
	c.Flags().BoolVar(&network, "network", false, "let sandboxed commands use the network")

	add("machine", &cobra.Command{Use: "peers", Short: "List the computers that have access", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			s, err := loadState()
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for id, p := range s.Peers {
				fmt.Fprintf(w, "%s\t%s\t%s\n", id, p.Name, p.Added.Local().Format("2006-01-02 15:04"))
			}
			return w.Flush()
		}})
	add("machine", &cobra.Command{Use: "revoke <id>", Short: "Take access away from a computer", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return revoke(args[0]) }})
	add("machine", &cobra.Command{Use: "approve [id]", Short: "Show waiting commands, or approve one", Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return approve(args) }})
	add("machine", &cobra.Command{Use: "log", Short: "Show what agents did here", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return showLog() }})

	var name string
	c = add("agent", &cobra.Command{Use: "add <code>", Short: "Add a machine with its code", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := addMachine(cmd.Context(), strings.Join(args, ""), name)
			if err != nil {
				return err
			}
			fmt.Printf("Connected to %s\n\nTry it:              hop run %s \"uname -a\"\nAdd to Claude Code:  claude mcp add --scope user hop -- hop mcp\nAdd to Codex:        codex mcp add hop -- hop mcp\n", n, n)
			return nil
		}})
	c.Flags().StringVar(&name, "name", "", "another name for the machine")
	add("agent", &cobra.Command{Use: "list", Short: "List your machines", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			m, err := loadMachines()
			if err != nil {
				return err
			}
			var names []string
			for n := range m {
				names = append(names, n)
			}
			sort.Strings(names)
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, n := range names {
				fmt.Fprintf(w, "%s\t%s@%s:%d\n", n, m[n].User, m[n].Address, m[n].Port)
			}
			return w.Flush()
		}})
	var host bool
	var timeout time.Duration
	c = add("agent", &cobra.Command{Use: "run <machine> <command>", Short: "Run a command on a machine", Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			code, err := callMachine(cmd.Context(), args[0], Request{Op: "run", Command: strings.Join(args[1:], " "), Host: host, Timeout: int(timeout.Seconds())}, os.Stdout, os.Stderr)
			if err == nil && code != 0 {
				return exitCode(code)
			}
			return err
		}})
	c.Flags().SetInterspersed(false)
	c.Flags().BoolVar(&host, "host", false, "run outside the sandbox (needs approval on that machine)")
	c.Flags().DurationVar(&timeout, "timeout", defaultTimeout, "stop after this long, 1h at most")
	add("agent", &cobra.Command{Use: "info <machine>", Short: "Show how a machine is doing", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := callMachine(cmd.Context(), args[0], Request{Op: "info"}, os.Stdout, os.Stderr)
			return err
		}})
	var force bool
	c = add("agent", &cobra.Command{Use: "remove <machine>", Short: "Remove a machine and its access", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := callMachine(cmd.Context(), args[0], Request{Op: "unpair"}, io.Discard, io.Discard); err != nil && !force {
				return fmt.Errorf("%w\nto remove it only here, use --force, and then `hop revoke` on that machine", err)
			}
			return forgetMachine(args[0])
		}})
	c.Flags().BoolVar(&force, "force", false, "remove it here even if the machine doesn't answer")
	add("agent", &cobra.Command{Use: "mcp", Short: "Serve the machines to an agent (the agent starts this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return serveMCP(cmd.Context()) }})

	var pairID, peerID string
	g := &cobra.Command{Use: "gate", Hidden: true, Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		if (pairID == "") == (peerID == "") {
			return errors.New("SSH starts this by itself")
		}
		runGate(pairID, peerID, os.Stdin, os.Stdout)
		return nil
	}}
	g.Flags().StringVar(&pairID, "pair", "", "")
	g.Flags().StringVar(&peerID, "peer", "", "")
	root.AddCommand(g)
	return root
}

func approve(args []string) error {
	s, err := loadState()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		for id, a := range s.Approvals {
			if !a.Approved && time.Now().Before(a.Expires) {
				fmt.Printf("%s  %s wants to run: %q\n", id, s.Peers[a.Peer].Name, a.Command)
			}
		}
		return nil
	}
	a, ok := s.Approvals[args[0]]
	if !ok || time.Now().After(a.Expires) {
		return errors.New("nothing with this id is waiting")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("approve it yourself, in a terminal")
	}
	// %q shows hidden characters, which could disguise the command.
	fmt.Printf("%s wants to run this once, outside the sandbox:\n\n  %q\n\nin %s\nType yes to allow it: ", s.Peers[a.Peer].Name, a.Command, a.Dir)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if strings.TrimSpace(line) != "yes" {
		return errors.New("not approved")
	}
	return updateState(func(s *State) error {
		now, ok := s.Approvals[args[0]]
		if !ok || now.Command != a.Command || now.Peer != a.Peer {
			return errors.New("it is no longer waiting")
		}
		now.Approved = true
		s.Approvals[args[0]] = now
		return nil
	})
}

func showLog() error {
	f, err := os.Open(filepath.Join(hopHome, "log.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	for {
		var e LogEntry
		if err := dec.Decode(&e); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		fmt.Printf("%s  %s  %s  %q  %q\n", e.Time.Local().Format("2006-01-02 15:04:05"), e.Peer, e.Op, e.Detail, e.Outcome)
	}
}
