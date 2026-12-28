package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
)

func linkCommand() *cobra.Command {
	var b client.Between
	var remove, asJSON bool
	c := &cobra.Command{Use: "link <machine> <other machine>", Short: "Let one machine work on another one", Args: cobra.ExactArgs(2),
		Long: "Let one machine work on another one, without this computer in between.\n\nThe first one never gets more rights on the other than this computer has there, and\nloses them together with it. An agent uses the link with `hop agent --machines`.",
		Example: "  hop link web db --mode sandbox          web can work on db, in the sandbox there\n  hop agent --machines web claude \"run the slow tests on db\"\n" +
			"  hop link --remove web db",
		RunE: func(cmd *cobra.Command, args []string) error {
			b.From, b.To = args[0], args[1]
			if remove {
				if err := b.Remove(cmd.Context()); err != nil {
					return err
				}
				fmt.Printf("%s can't work on %s any more\n", b.From, b.To)
				return nil
			}
			mode, err := b.Make(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(map[string]string{"from": b.From, "to": b.To, "mode": mode})
			}
			fmt.Printf("%s can work on %s now, with the rights: %s\n\nLet an agent use it:  hop agent --machines %[1]s claude \"...\"\nTake it away:         hop link --remove %[1]s %[2]s\n", b.From, b.To, mode)
			return nil
		}}
	c.Flags().StringVar(&b.Mode, "mode", "", "rights on the other machine: read-only, sandbox, host or full (default that of new computers there)")
	c.Flags().StringVar(&b.Name, "name", "", "name of the other machine on the first one (default that of here)")
	c.Flags().BoolVar(&remove, "remove", false, "take the link away again")
	c.MarkFlagsMutuallyExclusive("remove", "mode")
	jsonFlag(c, &asJSON)
	return c
}
