package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/skills"
)

func skillCommand() *cobra.Command {
	return &cobra.Command{Use: "skill [<agent>]...", Short: "Only the skill of hop: install it for an agent, or print it", ValidArgs: agents.ClientIDs(),
		Example: "  hop skill claude codex\n  hop skill                  prints it, for other agents",
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				_, err := os.Stdout.Write(skills.Hop)
				return err
			}
			var problems []error
			for _, id := range args {
				c, err := agents.FindClient(id)
				if err == nil {
					var path string
					if path, err = c.InstallSkill(skills.Hop); err == nil {
						fmt.Println("Installed", path)
					}
				}
				problems = append(problems, err)
			}
			return errors.Join(problems...)
		}}
}
