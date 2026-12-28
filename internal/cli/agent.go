package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

func agentCommand() *cobra.Command {
	var o runOptions
	var a proto.Agent
	var detach, restart bool
	c := &cobra.Command{Use: "agent <machine> <claude|codex> <task>", Short: "Give a task to a coding agent on a machine", Args: cobra.MinimumNArgs(3),
		Example: "  hop agent --here box claude \"fix the failing tests\"     on the project here, on a branch of its own\n  hop agent --dir myapp --branch box claude \"fix the failing tests\"\n  hop agent --here --browser box claude \"make the login page work on a phone, and look at it\"\n  hop agent -d box codex \"update the docs\"     in the background",
		Long:    "Give a task to a coding agent that runs on a machine, without questions.\nIn the sandbox, the owner prepares it there once with `hop login claude`.\nWith full rights, it can also use the login that the agent has there already.",
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := chosenEnv(o.env)
			if err != nil {
				return err
			}
			a.Name, a.Task = args[1], strings.Join(args[2:], " ")
			if err := hereAlone(o, a.Continue); err != nil {
				return err
			}
			name, err := chosenName(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			t, err := client.FindMachine(name)
			if err != nil {
				return err
			}
			req := proto.Request{Op: "start", ID: proto.LongID(), Agent: &a, Dir: o.dir, Env: env, Timeout: int(o.timeout.Seconds()), Keep: client.Forever, Restart: restart}
			here, err := takeHere(cmd.Context(), o.here)
			if err != nil {
				return err
			}
			if here != nil {
				a.Branch = true
				if err := bring(cmd.Context(), here, t, &req); err != nil {
					return err
				}
			}
			if detach {
				var id string
				if here != nil {
					id, err = here.StartAgent(cmd.Context(), t, req)
				} else {
					id, err = client.StartJob(cmd.Context(), t.Name, req)
				}
				if err != nil {
					return err
				}
				fmt.Println(id)
				fmt.Fprintf(os.Stderr, "It works on its own now. Watch it: hop logs -f %s %s\n", t.Name, id)
				if here != nil {
					fmt.Fprintf(os.Stderr, "Get its work: hop fetch %s %s\n", t.Name, id)
				}
				return nil
			}
			if here != nil {
				if err := here.Remember(cmd.Context(), req.ID); err != nil {
					return err
				}
			}
			fmt.Fprintf(os.Stderr, "hop: job %s; it goes on when the connection is lost\n", req.ID)
			err = follow(t, req, o, nil)
			var code exitCode
			switch {
			case err != nil && !errors.As(err, &code):
			case here != nil:
				// An interrupt ends the context of the command, not the wish for the work.
				text, problem := client.FetchWork(context.WithoutCancel(cmd.Context()), t.Name, req.ID, ".", false, false)
				if problem != nil {
					text = fmt.Sprintf("%s\nget its work with: hop fetch %s %s\n", proto.Printable(problem.Error()), t.Name, req.ID)
				}
				fmt.Fprint(os.Stderr, "hop: ", text)
			case a.Branch:
				fmt.Fprintf(os.Stderr, "hop: get its work with: git fetch hop://%s/%s %s\n", t.Name, strings.Trim(o.dir, "/"), proto.BranchOf(req.ID))
			}
			return err
		}}
	c.Flags().SetInterspersed(false)
	c.Flags().BoolVarP(&detach, "detach", "d", false, "don't wait for it, only print its id")
	c.Flags().StringVar(&o.dir, "dir", "", "folder in the shared folder to work in")
	c.Flags().BoolVar(&o.here, "here", false, hereUsage+", on a branch of its own")
	c.Flags().BoolVar(&a.Branch, "branch", false, "work on a git branch of its own, and commit there at the end")
	c.Flags().BoolVar(&a.Browser, "browser", false, "give it a browser, to look at the web app that it works on")
	c.Flags().BoolVar(&a.Machines, "machines", false, "let it work on the machines that its own is linked to, see `hop link`")
	c.Flags().BoolVar(&restart, "restart", false, "when the machine restarts, let it go on with its talk")
	c.Flags().StringVar(&a.Continue, "continue", "", "go on with the talk of an earlier job, by its id")
	c.Flags().StringVar(&a.Model, "model", "", "model for the agent")
	c.Flags().Float64Var(&a.Budget, "budget", 0, "most that it may spend, in US dollars (only claude)")
	c.Flags().BoolVar(&a.JSON, "json", false, "show the events of the agent as JSON lines, for programs")
	c.Flags().DurationVar(&o.timeout, "timeout", 0, "stop after this long (0: never)")
	c.Flags().StringArrayVar(&o.env, "env", nil, "variable for the agent: NAME, NAME=value or a pattern such as 'APP_*'")
	c.Flags().BoolVar(&o.raw, "raw", false, "let the output control this terminal, such as colors")
	return c
}
