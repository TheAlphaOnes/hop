package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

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
	var apply bool
	c := &cobra.Command{Use: "fetch <machine> <job>", Short: "Bring the branch of an agent's job into this repository", Args: cobra.ExactArgs(2),
		Example: "  hop fetch box <job>              its branch is then here\n  hop fetch --apply box <job>      and its changes are in your files",
		RunE: func(cmd *cobra.Command, args []string) error {
			text, err := client.FetchWork(cmd.Context(), args[0], args[1], ".", apply)
			fmt.Print(text)
			return err
		}}
	c.Flags().BoolVar(&apply, "apply", false, "also change the files here as the job did, without a commit")
	return c
}
