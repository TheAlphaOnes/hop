package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// statusWait is how long a machine has to answer. One that is off must not make
// the others wait.
const statusWait = 5 * time.Second

type machineStatus struct {
	client.MachineEntry
	Online       bool   `json:"online"`
	Milliseconds int64  `json:"milliseconds,omitempty"` // for one question and its answer
	Hop          string `json:"hop,omitempty"`
	Mode         string `json:"mode,omitempty"`
	Running      int    `json:"running"`
	Overload     string `json:"overload,omitempty"` // what it has too little of: memory or processor
	Error        string `json:"error,omitempty"`
	At           string `json:"at,omitempty"`   // the address that answered, of several
	Code         string `json:"code,omitempty"` // of the error, see docs/protocol.md
}

// hereStatus is this computer as a machine to control.
type hereStatus struct {
	Listens   string `json:"listens,omitempty"` // where hop serve lets computers in
	Autostart bool   `json:"autostart"`
	Mode      string `json:"mode"`
	Folder    string `json:"folder"`
	Sandbox   string `json:"sandbox,omitempty"` // which one, if one works
	Access    int    `json:"access"`            // computers that may come in
	Running   int    `json:"running"`
	Waiting   int    `json:"waiting"` // for the owner's yes
}

type agentStatus struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Tools bool   `json:"tools"` // of hop mcp
	Skill bool   `json:"skill"`
}

// trouble is something that does not work, and what to do about it.
type trouble struct {
	What string `json:"what"`
	Fix  string `json:"fix"`
}

type status struct {
	Hop      string          `json:"hop"`
	Machines []machineStatus `json:"machines"`
	Here     *hereStatus     `json:"here,omitempty"` // only if somebody has access
	Agents   []agentStatus   `json:"agents"`
	Problems []trouble       `json:"problems"`
}

func askStatus(ctx context.Context, m client.MachineEntry) machineStatus {
	s := machineStatus{MachineEntry: m}
	ctx, cancel := context.WithTimeout(ctx, statusWait)
	defer cancel()
	began := time.Now()
	var i proto.Info
	err := client.AskMachine(ctx, m.Name, proto.Request{Op: "info", Quick: true}, &i)
	if err != nil {
		p := proto.AsProblem(err)
		if ctx.Err() != nil {
			from := m.Address
			if len(m.Also) > 0 {
				from = "any of its addresses"
			}
			p = proto.NewProblem(proto.Unreachable, "no answer from %s", from)
		}
		s.Error, s.Code = p.Message, p.Code
		return s
	}
	s.Online, s.Milliseconds = true, time.Since(began).Milliseconds()
	s.Hop, s.Mode, s.Running, s.Overload = i.Hop, i.Mode, i.Sessions, i.Overload
	if len(m.Also) > 0 {
		s.At = client.UsedAddress(m.Name)
	}
	return s
}

// fixFor says what the user can do when a machine does not answer.
func fixFor(m machineStatus) string {
	switch {
	case m.Code == proto.NoAccess:
		return "its owner took the access away; run `hop share` there, then here `hop remove --force " + m.Name + "` and `hop add`"
	case m.Code == proto.WrongHost:
		return "if you set the machine up again, pair it again; if not, somebody may be in between"
	case strings.Contains(m.Error, "hop serve"):
		return "run `hop serve` on it"
	case len(m.Also) > 0:
		return "see that it is on; `hop address " + m.Name + "` shows which of its addresses answer"
	case m.Via == keys.Direct:
		return "see that it is on, in the same network or Tailscale, and that `hop serve` runs there; `hop address " + m.Name + " <address>` if it moved"
	}
	return "see that it is on, and in the same network or Tailscale; `hop address " + m.Name + " <address>` if it moved"
}

// look finds out how all is, at the same time where that takes long. With names,
// it looks only at those machines.
func look(ctx context.Context, names []string) (status, error) {
	s := status{Hop: proto.Hop, Machines: []machineStatus{}, Agents: []agentStatus{}, Problems: []trouble{}}
	list, err := client.MachineList()
	if err != nil {
		return s, err
	}
	if len(names) > 0 {
		targets, err := chosenMachines(strings.Join(names, ","))
		if err != nil {
			return s, err
		}
		list = nil
		for _, t := range targets {
			list = append(list, t.Entry())
		}
	}
	var all sync.WaitGroup
	s.Machines = make([]machineStatus, len(list))
	ssh := false
	for i, m := range list {
		ssh = ssh || m.Via != keys.Direct
		all.Go(func() { s.Machines[i] = askStatus(ctx, m) })
	}
	if len(names) == 0 {
		all.Go(func() { s.Agents = agentsHere(ctx) })
	}
	all.Wait()
	for _, m := range s.Machines {
		if m.Overload != "" {
			s.Problems = append(s.Problems, trouble{m.Name + " is overloaded: too little " + m.Overload, "see what takes it with `hop jobs " + m.Name + "`, and end a job with `hop stop`"})
		}
		if !m.Online {
			s.Problems = append(s.Problems, trouble{m.Name + " does not answer: " + m.Error, fixFor(m)})
		} else if older(m.Hop, proto.Hop) {
			s.Problems = append(s.Problems, trouble{m.Name + " has hop " + m.Hop + ", and this computer " + proto.Hop, "run `hop update " + m.Name + "`"})
		}
	}
	if len(names) > 0 {
		return s, nil
	}
	if _, err := exec.LookPath("ssh"); err != nil && ssh {
		s.Problems = append(s.Problems, trouble{"there is no ssh here, which some of your machines need", "install OpenSSH, or pair them with `hop share --direct`"})
	}
	if exe, err := os.Executable(); err == nil {
		if _, err := os.Lstat(filepath.Join(filepath.Dir(exe), client.GitHelper)); err == nil {
			if _, err := exec.LookPath(client.GitHelper); err != nil {
				s.Problems = append(s.Problems, trouble{"git can't find hop, so hop:// addresses don't work", "add " + filepath.Dir(exe) + " to your PATH"})
			}
		}
	}
	for _, a := range s.Agents {
		if a.Tools && !a.Skill {
			s.Problems = append(s.Problems, trouble{a.Name + " has an old skill of hop, or none", "run `hop setup " + a.ID + "`"})
		}
	}
	here, problems, err := lookHere()
	s.Here, s.Problems = here, append(s.Problems, problems...)
	return s, err
}

// older compares versions such as 0.4.0. What it can't read is not older.
func older(a, b string) bool {
	var x, y [3]int
	if _, err := fmt.Sscanf(a, "%d.%d.%d", &x[0], &x[1], &x[2]); err != nil {
		return false
	}
	if _, err := fmt.Sscanf(b, "%d.%d.%d", &y[0], &y[1], &y[2]); err != nil {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

func (s status) print() {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Println("hop", s.Hop)
	if len(s.Machines) > 0 {
		fmt.Print("\nMachines\n")
	}
	for _, m := range s.Machines {
		how := "offline"
		if !m.Seen.IsZero() {
			how += ", seen " + ago(time.Since(m.Seen))
		}
		if m.Online {
			how = fmt.Sprintf("online, %d ms", m.Milliseconds)
		}
		detail := ""
		if m.Online {
			detail = fmt.Sprintf("%s, %d running, hop %s", m.Mode, m.Running, m.Hop)
			if m.At != "" {
				detail += ", at " + m.At
			}
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", m.Name, how, m.Via, proto.Printable(detail))
	}
	w.Flush()
	if h := s.Here; h != nil {
		fmt.Print("\nThis computer, for others\n")
		listens := "only through SSH"
		if h.Listens != "" {
			listens = h.Listens
			if h.Autostart {
				listens += ", also after a restart"
			}
		}
		fmt.Fprintf(w, "  access\t%d %s, %s\n  running\t%d\n  listens\t%s\n  folder\t%s\n", h.Access, plural(h.Access, "computer"), h.Mode, h.Running, listens, h.Folder)
		if h.Sandbox != "" {
			fmt.Fprintf(w, "  sandbox\t%s\n", h.Sandbox)
		}
		w.Flush()
	}
	var can, not []string
	for _, a := range s.Agents {
		if a.Tools {
			can = append(can, a.Name)
		} else {
			not = append(not, a.Name)
		}
	}
	if len(s.Agents) > 0 {
		fmt.Print("\nAgents on this computer\n")
	}
	if len(can) > 0 {
		fmt.Fprintf(w, "  use your machines\t%s\n", strings.Join(can, ", "))
	}
	if len(not) > 0 {
		fmt.Fprintf(w, "  not set up\t%s (`hop setup`)\n", strings.Join(not, ", "))
	}
	w.Flush()
	fmt.Println()
	for _, p := range s.Problems {
		fmt.Printf("! %s\n  %s\n", proto.Printable(p.What), p.Fix)
	}
	switch {
	case len(s.Problems) > 0:
	case len(s.Machines) == 0 && s.Here == nil:
		fmt.Println("Nothing is connected yet. Run `hop`, and it asks what you want to do.")
	default:
		fmt.Println("All is well.")
	}
}

// ago says roughly how long something is over.
func ago(d time.Duration) string {
	for _, u := range []struct {
		name string
		long time.Duration
	}{{"day", 24 * time.Hour}, {"hour", time.Hour}, {"minute", time.Minute}} {
		if n := int(d / u.long); n > 0 {
			return fmt.Sprintf("%d %s ago", n, plural(n, u.name))
		}
	}
	return "just now"
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func statusCommand() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "status [<machine>[,<machine>...]]", Aliases: []string{"doctor"}, Short: "Show whether all works, and how to fix what doesn't",
		Long:    "Show whether all works, and how to fix what doesn't.\n\nWith the name of a machine, it fails when that machine does not answer, for scripts.",
		Example: "  hop status\n  hop status box && hop run box \"make\"", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := look(cmd.Context(), args)
			if err != nil {
				return err
			}
			if asJSON {
				err = printJSON(s)
			} else {
				s.print()
			}
			if err != nil || len(args) == 0 {
				return err
			}
			for _, m := range s.Machines {
				if !m.Online {
					err = errors.Join(err, exitCode(1))
				}
			}
			return err
		}}
	jsonFlag(c, &asJSON)
	return c
}
