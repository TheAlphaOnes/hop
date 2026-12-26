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
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const version = "0.3.0"

type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

func main() {
	if len(os.Args) > 1 && os.Args[1] == "inside" { // before hop makes its folder
		err := runInside(os.Args[2:])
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
		fmt.Fprintln(os.Stderr, "hop:", printable(err.Error()))
		os.Exit(1)
	}
}

func rootCommand() *cobra.Command {
	root := &cobra.Command{Use: "hop", Short: "Let your agents work on your other computers", Version: version,
		SilenceUsage: true, SilenceErrors: true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			if hopHome == "" {
				hopHome = os.Getenv("HOP_HOME")
			}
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
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	root.SetContext(ctx)
	root.PersistentFlags().StringVar(&hopHome, "home", "", "folder for hop's own files (default $HOP_HOME or ~/.hop)")
	root.AddGroup(&cobra.Group{ID: "agent", Title: "On the computer with your agent:"},
		&cobra.Group{ID: "machine", Title: "On the machine to control:"})
	add := func(group string, c *cobra.Command) *cobra.Command { c.GroupID = group; root.AddCommand(c); return c }

	var o shareOptions
	c := add("machine", &cobra.Command{Use: "share", Short: "Make a one-time code for this machine", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := o.fill(cmd.Flags().Changed("direct")); err != nil {
				return err
			}
			code, err := share(o)
			if err != nil {
				return err
			}
			s, err := loadState()
			if err != nil {
				return err
			}
			way := "SSH"
			if code.Via == viaDirect {
				way = "direct, without SSH"
			}
			fmt.Printf("Reachable at:  %s (port %d, %s)\nMode:          %s\nShared folder: %s\n\n", code.Address, code.Port, way, s.Mode, s.Workspace)
			fmt.Printf("Paste this on your agent's computer. It works once, for %d minutes, so keep it private:\n\n  hop add %s\n\n", int(o.Life.Minutes()), code)
			if code.Via == viaDirect {
				fmt.Printf("hop listens in the background now. After a restart of this machine, run: hop serve\n")
			}
			return nil
		}})
	c.Flags().StringVar(&o.Address, "address", "", "IP, domain or Tailscale name (found by itself)")
	c.Flags().IntVar(&o.Port, "port", 0, "port of SSH, or of hop with --direct (default from hop config)")
	c.Flags().BoolVar(&o.Direct, "direct", false, "without SSH: hop itself listens, and lets in only paired computers")
	c.Flags().StringVar(&o.Name, "name", "", "name for this machine")
	c.Flags().StringVar(&o.Dir, "dir", "", "folder that agents may use (default ~/hop-workspace)")
	c.Flags().StringVar(&o.AuthorizedKeys, "authorized-keys", "", "SSH's list of allowed keys (default ~/.ssh/authorized_keys)")

	for _, c := range append(grantCommands(), loginCommands()...) {
		add("machine", c)
	}
	add("machine", serveCommand())
	root.AddCommand(configCommand())
	add("machine", &cobra.Command{Use: "peers", Short: "List the computers that have access", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			s, err := loadState()
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for id, p := range s.Peers {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", id, p.Name, p.Added.Local().Format("2006-01-02 15:04"), s.grant(id))
			}
			return w.Flush()
		}})
	add("machine", &cobra.Command{Use: "revoke <id>", Short: "Take access away from a computer", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return revoke(args[0]) }})
	add("machine", &cobra.Command{Use: "kill [id]", Short: "Stop what agents run here now: everything, or one job", Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 1 {
				return stopSession(args[0])
			}
			return stopAll("")
		}})
	add("machine", &cobra.Command{Use: "running", Short: "Show what agents run here now", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			all, err := allRecords("")
			for _, r := range all {
				if r.lives() {
					fmt.Println(printable(r.String()))
				}
			}
			return err
		}})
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
			list, err := machineList()
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, m := range list {
				fmt.Fprintf(w, "%s\t%s@%s:%d\n", m.Name, m.User, m.Address, m.Port)
			}
			return w.Flush()
		}})
	add("agent", addressCommand())
	for _, c := range jobCommands() {
		add("agent", c)
	}
	add("agent", agentCommand())
	add("agent", gitCommand())
	add("agent", &cobra.Command{Use: "info <machine>", Short: "Show how a machine is doing", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var i Info
			if err := askMachine(cmd.Context(), args[0], Request{Op: "info"}, &i); err != nil {
				return err
			}
			fmt.Println(printable(i.String()))
			return nil
		}})
	var force bool
	c = add("agent", &cobra.Command{Use: "remove <machine>", Short: "Remove a machine and its access", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return removeMachine(cmd.Context(), args[0], force)
		}})
	c.Flags().BoolVar(&force, "force", false, "remove it here even if the machine doesn't answer")
	add("agent", &cobra.Command{Use: "mcp", Short: "Serve the machines to an agent (the agent starts this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return serveMCP(cmd.Context()) }})
	add("agent", &cobra.Command{Use: "api", Short: "Serve one request to a program (the SDKs start this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			serveAPI(cmd.Context(), os.Stdin, os.Stdout)
			return nil
		}})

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
	root.AddCommand(&cobra.Command{Use: "git-remote", Hidden: true, Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error { return serveGit(args[1]) }})
	root.AddCommand(&cobra.Command{Use: "keeper", Hidden: true, Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return runKeeper(args[0], os.Stdin) }})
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
				typing := ""
				if a.Input {
					typing = ", and to type into it"
				}
				fmt.Printf("%s  %s wants to run: %s in %q%s\n", id, s.Peers[a.Peer].Name, quoteCommand(a.Command), a.Dir, typing)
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
	// Quoted, so hidden characters can't disguise the command.
	fmt.Printf("%s wants to run this once, outside the sandbox and with all your rights. It could also change the rules of hop itself:\n\n  %s\n\nin %q\n", s.Peers[a.Peer].Name, quoteCommand(a.Command), a.Dir)
	if a.Input {
		fmt.Println("The agent can also type into it while it runs. If it is a shell, that allows everything.")
	}
	if folder, err := realPath(s.Workspace); err == nil && (inside(folder, a.Dir) || strings.Contains(strings.Join(a.Command, " "), filepath.Base(folder))) {
		fmt.Println("It uses the shared folder. Agents can change the files there, also after you approve.")
	}
	fmt.Print("\nType yes to allow it: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if strings.TrimSpace(line) != "yes" {
		return errors.New("not approved")
	}
	return updateState(func(s *State) error {
		now, ok := s.Approvals[args[0]]
		if !ok || !now.same(a) {
			return errors.New("it is no longer waiting")
		}
		now.Approved = true
		s.Approvals[args[0]] = now
		return nil
	})
}

func showLog() error {
	f, err := os.Open(logPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		line, err := readLine(r)
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return err
		}
		var e LogEntry
		if json.Unmarshal(line, &e) != nil {
			fmt.Println("(a line that can't be read)")
			continue
		}
		fmt.Printf("%s  %q  %q  %s  %q\n", e.Time.Local().Format("2006-01-02 15:04:05"), e.Peer, e.Op, strconv.QuoteToGraphic(e.Detail), e.Outcome)
	}
}
