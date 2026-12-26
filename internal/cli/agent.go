package cli

import (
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
	var detach bool
	c := &cobra.Command{Use: "agent <machine> <claude|codex> <task>", Short: "Give a task to a coding agent on a machine", Args: cobra.MinimumNArgs(3),
		Example: "  hop agent --dir myapp --branch box claude \"fix the failing tests\"\n  hop agent -d box codex \"update the docs\"     in the background",
		Long:    "Give a task to a coding agent that runs on a machine, without questions.\nIn the sandbox, the owner prepares it there once with `hop login claude`.\nWith full rights, it can also use the login that the agent has there already.",
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := client.FindMachine(args[0])
			if err != nil {
				return err
			}
			env, err := chosenEnv(o.env)
			if err != nil {
				return err
			}
			a.Name, a.Task = args[1], strings.Join(args[2:], " ")
			req := proto.Request{Op: "start", ID: proto.LongID(), Agent: &a, Dir: o.dir, Env: env, Timeout: int(o.timeout.Seconds()), Keep: client.Forever}
			if detach {
				id, err := client.StartJob(cmd.Context(), args[0], req)
				if err == nil {
					fmt.Println(id)
					fmt.Fprintf(os.Stderr, "It works on its own now. Watch it: hop logs -f %s %s\n", t.Name, id)
				}
				return err
			}
			fmt.Fprintf(os.Stderr, "hop: job %s; it goes on when the connection is lost\n", req.ID)
			err = follow(t, req, o, nil)
			var code exitCode
			if a.Branch && (err == nil || errors.As(err, &code)) {
				fmt.Fprintf(os.Stderr, "hop: get its work with: git fetch hop://%s/%s %s\n", t.Name, strings.Trim(o.dir, "/"), proto.BranchOf(req.ID))
			}
			return err
		}}
	c.Flags().SetInterspersed(false)
	c.Flags().BoolVarP(&detach, "detach", "d", false, "don't wait for it, only print its id")
	c.Flags().StringVar(&o.dir, "dir", "", "folder in the shared folder to work in")
	c.Flags().BoolVar(&a.Branch, "branch", false, "work on a git branch of its own, and commit there at the end")
	c.Flags().StringVar(&a.Continue, "continue", "", "go on with the talk of an earlier job, by its id")
	c.Flags().StringVar(&a.Model, "model", "", "model for the agent")
	c.Flags().Float64Var(&a.Budget, "budget", 0, "most that it may spend, in US dollars (only claude)")
	c.Flags().BoolVar(&a.JSON, "json", false, "show the events of the agent as JSON lines, for programs")
	c.Flags().DurationVar(&o.timeout, "timeout", 0, "stop after this long (0: never)")
	c.Flags().StringArrayVar(&o.env, "env", nil, "variable for the agent: NAME, NAME=value or a pattern such as 'APP_*'")
	c.Flags().BoolVar(&o.raw, "raw", false, "let the output control this terminal, such as colors")
	return c
}
