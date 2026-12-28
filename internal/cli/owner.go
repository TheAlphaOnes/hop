//go:build linux || darwin

package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/session"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// question is a command that waits for the owner's yes.
type question struct {
	ID   string `json:"id"`
	Name string `json:"name"` // of the computer that asks
	machine.Approval
}

func questions(s *machine.State) []question {
	all := []question{}
	for id, a := range s.Approvals {
		if !a.Approved && !a.Denied && time.Now().Before(a.Expires) {
			all = append(all, question{id, s.Peers[a.Peer].Name, a})
		}
	}
	slices.SortFunc(all, func(a, b question) int { return a.Expires.Compare(b.Expires) })
	return all
}

func showQuestions(asJSON bool) error {
	s, err := machine.LoadState()
	if err != nil {
		return err
	}
	all := questions(s)
	if asJSON {
		return printJSON(all)
	}
	for _, q := range all {
		typing := ""
		if q.Input {
			typing = ", and to type into it"
		}
		if q.Terminal {
			typing = ", in a terminal that it types into"
		}
		fmt.Printf("%s  %s wants to run: %s in %q%s\n", q.ID, q.Name, proto.QuoteCommand(q.Command), q.Dir, typing)
	}
	if len(all) == 0 {
		fmt.Fprintln(os.Stderr, "Nothing is waiting. To never be asked on a server that is all for agents: hop mode full")
	}
	return nil
}

func approve(id string) error {
	s, err := machine.LoadState()
	if err != nil {
		return err
	}
	a, ok := s.Approvals[id]
	if !ok || a.Denied || time.Now().After(a.Expires) {
		return errors.New("nothing with this id is waiting")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("approve it yourself, in a terminal")
	}
	// Quoted, so hidden characters can't disguise the command.
	fmt.Printf("%s wants to run this once, outside the sandbox and with all your rights. It could also change the rules of hop itself:\n\n  %s\n\nin %q\n", s.Peers[a.Peer].Name, proto.QuoteCommand(a.Command), a.Dir)
	if a.Terminal {
		fmt.Println("It wants a terminal for it, as if it sat there.")
	}
	if a.Input {
		fmt.Println("The agent can also type into it while it runs. If it is a shell, that allows everything.")
	}
	if folder, err := store.RealPath(s.Workspace); err == nil && (store.Inside(folder, a.Dir) || strings.Contains(strings.Join(a.Command, " "), filepath.Base(folder))) {
		fmt.Println("It uses the shared folder. Agents can change the files there, also after you approve.")
	}
	fmt.Print("\nType yes to allow it: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if strings.TrimSpace(line) != "yes" {
		return errors.New("not approved. It still waits; to refuse it: hop approve --deny " + id)
	}
	return machine.Allow(id, a)
}

// ownerCommands are the small ones for who came in, and what runs.
func ownerCommands() []*cobra.Command {
	return []*cobra.Command{peersCommand(), approveCommand(), logCommand(), runningCommand(),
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
	}
}

func approveCommand() *cobra.Command {
	var deny, asJSON bool
	c := &cobra.Command{Use: "approve [id]", Short: "Show waiting commands, or approve or refuse one", Args: cobra.MaximumNArgs(1),
		Example: "  hop approve                 what waits\n  hop approve 5b8e02c1        read it, and say yes\n  hop approve --deny 5b8e02c1",
		RunE: func(_ *cobra.Command, args []string) error {
			switch {
			case deny && len(args) == 0:
				return errors.New("say which one to refuse; `hop approve` shows them")
			case len(args) == 0:
				return showQuestions(asJSON)
			case !deny:
				return approve(args[0])
			}
			err := machine.Deny(args[0])
			if err == nil {
				fmt.Println("Refused. The agent is told when it asks again within a few minutes.")
			}
			return err
		}}
	c.Flags().BoolVar(&deny, "deny", false, "refuse it, so that the agent stops waiting")
	jsonFlag(c, &asJSON)
	return c
}

// through says which computer let another one in.
func through(s *machine.State, p machine.Peer) string {
	if p.Under == "" {
		return ""
	}
	return fmt.Sprintf(" (linked by %s, and never more than that has)", proto.Printable(s.Peers[p.Under].Name))
}

func peersCommand() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "peers", Short: "List the computers that have access", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			s, all, err := peersHere()
			if err != nil {
				return err
			}
			if asJSON {
				type peer struct {
					ID    string    `json:"id"`
					Name  string    `json:"name"`
					Added time.Time `json:"added"`
					Under string    `json:"under,omitempty"`
					machine.Grant
				}
				list := []peer{}
				for _, p := range all {
					list = append(list, peer{p.id, p.Name, p.Added, p.Under, s.GrantOf(p.id)})
				}
				return printJSON(list)
			}
			if len(all) == 0 {
				fmt.Fprintln(os.Stderr, "Nobody has access yet. `hop share` makes a code for another computer.")
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, p := range all {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s%s\n", p.id, p.Name, p.Added.Local().Format("2006-01-02 15:04"), s.GrantOf(p.id), through(s, p.Peer))
			}
			return w.Flush()
		}}
	jsonFlag(c, &asJSON)
	return c
}

func runningCommand() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "running", Short: "Show what agents run here now", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			all, err := session.All("")
			if err != nil {
				return err
			}
			all = slices.DeleteFunc(all, func(r proto.Record) bool { return !r.Lives() })
			if asJSON {
				return printJSON(append([]proto.Record{}, all...))
			}
			for _, r := range all {
				fmt.Println(proto.Printable(r.String()))
			}
			if len(all) == 0 {
				fmt.Fprintln(os.Stderr, "Nothing runs.")
			}
			return nil
		}}
	jsonFlag(c, &asJSON)
	return c
}
