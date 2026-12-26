//go:build linux || darwin

package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/session"
	"github.com/TheAlphaOnes/hop/internal/store"
)

func approve(args []string) error {
	s, err := machine.LoadState()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		waiting := 0
		for id, a := range s.Approvals {
			if !a.Approved && time.Now().Before(a.Expires) {
				typing := ""
				if a.Input {
					typing = ", and to type into it"
				}
				fmt.Printf("%s  %s wants to run: %s in %q%s\n", id, s.Peers[a.Peer].Name, proto.QuoteCommand(a.Command), a.Dir, typing)
				waiting++
			}
		}
		if waiting == 0 {
			fmt.Fprintln(os.Stderr, "Nothing is waiting. To never be asked on a server that is all for agents: hop mode full")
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
	fmt.Printf("%s wants to run this once, outside the sandbox and with all your rights. It could also change the rules of hop itself:\n\n  %s\n\nin %q\n", s.Peers[a.Peer].Name, proto.QuoteCommand(a.Command), a.Dir)
	if a.Input {
		fmt.Println("The agent can also type into it while it runs. If it is a shell, that allows everything.")
	}
	if folder, err := store.RealPath(s.Workspace); err == nil && (store.Inside(folder, a.Dir) || strings.Contains(strings.Join(a.Command, " "), filepath.Base(folder))) {
		fmt.Println("It uses the shared folder. Agents can change the files there, also after you approve.")
	}
	fmt.Print("\nType yes to allow it: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if strings.TrimSpace(line) != "yes" {
		return errors.New("not approved")
	}
	return machine.Allow(args[0], a)
}

func showLog() error {
	f, err := os.Open(audit.LogPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		line, err := proto.ReadLine(r)
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return err
		}
		var e audit.Entry
		if json.Unmarshal(line, &e) != nil {
			fmt.Println("(a line that can't be read)")
			continue
		}
		fmt.Printf("%s  %q  %q  %s  %q\n", e.Time.Local().Format("2006-01-02 15:04:05"), e.Peer, e.Op, strconv.QuoteToGraphic(e.Detail), e.Outcome)
	}
}

// ownerCommands are the small ones for who came in, and what runs.
func ownerCommands() []*cobra.Command {
	return []*cobra.Command{
		{Use: "peers", Short: "List the computers that have access", Args: cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error { return showPeers() }},
		{Use: "revoke <id>", Short: "Take access away from a computer", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				err := machine.Revoke(args[0])
				if err == nil {
					fmt.Println("It has no access any more, and what it ran is stopped.")
				}
				return err
			}},
		{Use: "kill [id]", Short: "Stop what agents run here now: everything, or one job", Args: cobra.MaximumNArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				if len(args) == 1 {
					return session.Stop(args[0])
				}
				return machine.StopAll("")
			}},
		{Use: "running", Short: "Show what agents run here now", Args: cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error { return showRunning() }},
		{Use: "approve [id]", Short: "Show waiting commands, or approve one", Args: cobra.MaximumNArgs(1),
			RunE: func(_ *cobra.Command, args []string) error { return approve(args) }},
		{Use: "log", Short: "Show what agents did here", Args: cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error { return showLog() }},
	}
}

func showPeers() error {
	s, err := machine.LoadState()
	if err != nil {
		return err
	}
	if len(s.Peers) == 0 {
		fmt.Fprintln(os.Stderr, "Nobody has access yet. `hop share` makes a code for another computer.")
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	for id, p := range s.Peers {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", id, p.Name, p.Added.Local().Format("2006-01-02 15:04"), s.GrantOf(id))
	}
	return w.Flush()
}

func showRunning() error {
	all, err := session.All("")
	running := 0
	for _, r := range all {
		if r.Lives() {
			running++
			fmt.Println(proto.Printable(r.String()))
		}
	}
	if err == nil && running == 0 {
		fmt.Fprintln(os.Stderr, "Nothing runs.")
	}
	return err
}
