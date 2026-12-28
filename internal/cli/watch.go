package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

func watchCommand() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "watch [<machine>[,<machine>...]]", Short: "Tell what starts, ends and waits for a yes, on all machines by default", Args: cobra.MaximumNArgs(1),
		Long: "Tells what happens on your machines, one line for each news: the jobs that start and end,\n" +
			"the commands that wait for a yes, and machines that are offline. Only your own jobs are told.\n" +
			"It goes on until you press ctrl+c.",
		Example: "  hop watch\n  hop watch box,pi\n  hop watch --json box     one JSON object per line, as `hop api` gives it",
		RunE: func(cmd *cobra.Command, args []string) error {
			var machines []string
			if len(args) > 0 && args[0] != "all" {
				for name := range strings.SplitSeq(args[0], ",") {
					machines = append(machines, strings.TrimSpace(name))
				}
			}
			show, err := newsPrinter(machines)
			if err != nil {
				return err
			}
			if asJSON {
				lines := json.NewEncoder(os.Stdout)
				show = func(n client.News) error { return lines.Encode(n) }
			}
			err = client.Watch(cmd.Context(), machines, show)
			if cmd.Context().Err() != nil {
				return exitCode(130)
			}
			return err
		}}
	jsonFlag(c, &asJSON)
	return c
}

// newsPrinter writes news for people, with the names of the machines in a column.
func newsPrinter(machines []string) (func(client.News) error, error) {
	list, err := client.MachineList()
	if err != nil {
		return nil, err
	}
	if len(machines) == 0 {
		if len(list) == 0 {
			sayNoMachines()
		}
		for _, m := range list {
			machines = append(machines, m.Name)
		}
	}
	width := 0
	for _, name := range machines {
		width = max(width, len(name))
	}
	return func(n client.News) error {
		for _, text := range newsText(n) {
			line := fmt.Sprintf("%s  %-*s  %s", time.Now().Format("15:04:05"), width, n.Machine, text)
			if _, err := fmt.Println(proto.Printable(strings.ReplaceAll(line, "\n", " "))); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

// newsText gives the lines of one news, without time and machine.
func newsText(n client.News) []string {
	line := func(kind string, parts ...string) string {
		return strings.TrimRight(fmt.Sprintf("%-8s %s", kind, strings.Join(parts, "  ")), " ")
	}
	runs := func(kind string, r proto.Record) string {
		if r.End != nil {
			return line(kind, r.ID, r.End.String(), r.What())
		}
		return line(kind, r.ID, r.What())
	}
	waits := func(a proto.Approval) string {
		return line("waits", a.ID, proto.QuoteCommand(a.Command), "run `hop approve "+a.ID+"` on that machine")
	}
	switch {
	case n.Error != nil:
		return []string{line("error", n.Error.Message)}
	case n.Link == "lost":
		return []string{line("offline")}
	case n.Link == "back":
		return []string{line("online")}
	}
	overloaded := func(e *proto.Event) string {
		if e.Session == nil {
			return line("overload", e.Overload.String())
		}
		most := "most goes to " + e.Session.ID
		if u := e.Session.Uses; u != nil {
			most += " (" + u.String() + ")"
		}
		return line("overload", e.Overload.String(), most, e.Session.What())
	}
	var all []string
	switch e := n.Event; e.Type {
	case proto.EventState:
		for _, r := range e.Sessions {
			all = append(all, runs("runs", r))
		}
		for _, a := range e.Approvals {
			all = append(all, waits(a))
		}
		if e.Overload != nil {
			all = append(all, overloaded(e))
		}
	case proto.EventOverload:
		all = []string{overloaded(e)}
	case proto.EventRelieved:
		all = []string{line("relieved")}
	case proto.EventStarted:
		r := *e.Session
		r.End = nil // one that is over already says so in the next line
		all = []string{runs("started", r)}
	case proto.EventEnded:
		all = []string{runs("ended", *e.Session)}
	case proto.EventApproval:
		all = []string{waits(*e.Approval)}
	case proto.EventAnswered:
		all = []string{line("answered", e.Approval.ID, proto.QuoteCommand(e.Approval.Command))}
	}
	return all
}
