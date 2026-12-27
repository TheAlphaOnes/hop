package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/store"
	"github.com/TheAlphaOnes/hop/skills"
)

// agentsHere looks at the agents that are installed, at the same time.
func agentsHere(ctx context.Context) []agentStatus {
	found := []agentStatus{}
	for _, c := range agents.Clients {
		if c.Installed() {
			found = append(found, agentStatus{ID: c.ID, Name: c.Name})
		}
	}
	var all sync.WaitGroup
	for i := range found {
		all.Go(func() {
			if c, err := agents.FindClient(found[i].ID); err == nil {
				found[i].Tools, found[i].Skill = c.HasTools(ctx), c.HasSkill(skills.Hop)
			}
		})
	}
	all.Wait()
	return found
}

// setUp gives an agent the tools and the skill of hop. It can be done again, such
// as after an update.
func setUp(ctx context.Context, id string) error {
	c, err := agents.FindClient(id)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if !c.HasTools(ctx) {
		if err := c.AddTools(ctx, store.Lasting(exe)); err != nil {
			return err
		}
	}
	if _, err := c.InstallSkill(skills.Hop); err != nil {
		return err
	}
	fmt.Printf("%s has it from its next start.\n", c.Name)
	return nil
}

// offerAgents asks for each agent on this computer whether it may use the machines.
func offerAgents(ctx context.Context, l *lines) error {
	found := agentsHere(ctx)
	for _, a := range found {
		if a.Tools && a.Skill {
			fmt.Printf("%s can use your machines.\n", a.Name)
			continue
		}
		if yes, err := l.yes("Let " + a.Name + " use your machines?"); err != nil {
			return err
		} else if yes {
			tell(setUp(ctx, a.ID))
		}
	}
	if len(found) == 0 {
		fmt.Println("For an agent with MCP, the command is `hop mcp`. `hop skill` prints how to use hop.")
	}
	return nil
}

func setupCommand() *cobra.Command {
	return &cobra.Command{Use: "setup [<agent>]...", Short: "Let the agents on this computer use your machines", ValidArgs: agents.ClientIDs(),
		Long: "Let the agents on this computer use your machines: it adds the MCP server of hop to them,\nand the skill that teaches them to use it well. Do it again after an update of hop.\n\nhop knows " +
			strings.Join(agents.ClientIDs(), ", ") + ".",
		Example: "  hop setup                  asks for each one that is installed\n  hop setup claude cursor",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				if !inTerminal() {
					return errors.New("name the agents: " + strings.Join(agents.ClientIDs(), ", "))
				}
				return leaving(offerAgents(cmd.Context(), newLines()))
			}
			var problems []error
			for _, id := range args {
				problems = append(problems, setUp(cmd.Context(), id))
			}
			return errors.Join(problems...)
		}}
}
