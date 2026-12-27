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

const hereUsage = "take the git repository of this folder along, also what is not committed, and start there"

// hereAlone says why --here can't be used with an option that names another place.
func hereAlone(o runOptions, earlier string) error {
	switch {
	case !o.here:
	case o.dir != "":
		return errors.New("--here and --dir don't go together: --here starts in the copy of your folder")
	case o.host:
		return errors.New("--here and --host don't go together: the copy is in the shared folder")
	case earlier != "":
		return errors.New("--here and --continue don't go together: an agent goes on in the folder that it had")
	}
	return nil
}

// takeHere gives the project of the current folder, when --here asks for it.
func takeHere(ctx context.Context, wanted bool) (*client.Project, error) {
	if !wanted {
		return nil, nil
	}
	p, err := client.TakeProject(ctx, ".")
	if err == nil {
		fmt.Fprintln(os.Stderr, "hop:", proto.Printable(p.String()))
	}
	return p, err
}

// bring sends a project to a machine, and lets the request start in it.
func bring(ctx context.Context, p *client.Project, t client.Target, req *proto.Request) (err error) {
	if p != nil {
		req.Dir, err = p.Send(ctx, t)
	}
	return err
}

func takeAlong(ctx context.Context, wanted bool, t client.Target, req *proto.Request) error {
	p, err := takeHere(ctx, wanted)
	if err != nil {
		return err
	}
	return bring(ctx, p, t, req)
}

func fetchCommand() *cobra.Command {
	var apply, chat bool
	c := &cobra.Command{Use: "fetch <machine> <job>", Short: "Bring the branch of an agent's job into this repository", Args: cobra.ExactArgs(2),
		Example: "  hop fetch box <job>              its branch is then here\n  hop fetch --apply box <job>      and its changes are in your files\n  hop fetch --apply --chat box <job>   and you can go on with its chat here",
		RunE: func(cmd *cobra.Command, args []string) error {
			text, err := client.FetchWork(cmd.Context(), args[0], args[1], ".", apply, chat)
			fmt.Print(text)
			return err
		}}
	c.Flags().BoolVar(&apply, "apply", false, "also change the files here as the job did, without a commit")
	c.Flags().BoolVar(&chat, "chat", false, "also bring its chat, to go on with it here")
	return c
}

func moveCommand() *cobra.Command {
	var m client.Move
	c := &cobra.Command{Use: "move <machine> [what to do next]", Short: "Let the agent of this folder go on on a machine, with its chat", Args: cobra.MinimumNArgs(1),
		Long: "Let Claude Code or Codex go on on a machine: with the newest chat of this folder, and the project as it\nis now, also what is not committed. It works there by itself, on a git branch of its own. Your chat\nand your files here stay as they are.\n\n" +
			"A chat can have secrets in it, such as files that the agent read. Move it only to a machine that you trust with them.",
		Example: "  hop move box\n  hop move box \"finish the tests, then the docs\"\n  hop fetch --apply --chat box <job>      brings the work and the chat back",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := chosenName(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			t, err := client.FindMachine(name)
			if err != nil {
				return err
			}
			m.Agent.Task = strings.Join(args[1:], " ")
			id, text, err := m.Start(cmd.Context(), t, ".")
			if err != nil {
				return err
			}
			fmt.Println(id)
			fmt.Fprintf(os.Stderr, "hop: %s\nIt goes on there now. Watch it:  hop logs -f %s %s\nBring it back:                 hop fetch --apply --chat %[2]s %[3]s\n", proto.Printable(text), t.Name, id)
			return nil
		}}
	c.Flags().SetInterspersed(false)
	c.Flags().StringVar(&m.Agent.Name, "agent", "", "claude or codex (default the one of the newest chat)")
	c.Flags().StringVar(&m.Chat, "chat", "", "id of another chat, from any folder")
	c.Flags().StringVar(&m.Agent.Model, "model", "", "model for the agent")
	c.Flags().BoolVar(&m.Agent.Browser, "browser", false, "give it a browser, to look at the web app that it works on")
	return c
}
