//go:build linux || darwin

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/machine"
)

// readSecret asks without showing it, or takes it from a pipe.
func readSecret(ask string) (string, error) {
	var b []byte
	var err error
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, ask)
		b, err = term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
	} else {
		b, err = io.ReadAll(io.LimitReader(os.Stdin, 16<<10))
	}
	key := strings.TrimSpace(string(b))
	if err == nil && (key == "" || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' })) {
		err = errors.New("this is not a key")
	}
	return key, err
}

func loginCommand() *cobra.Command {
	var peer, gateway string
	c := &cobra.Command{Use: "login <claude|codex>", Short: "Let agents here use your key, without seeing it", Args: cobra.ExactArgs(1),
		Long: "Keeps a key for a coding agent on this machine, and lets the sandbox start that agent.\nThe agent never sees the key: hop adds it outside of the sandbox, and only for requests to its model.",
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if _, known := agents.All[name]; !known {
				return fmt.Errorf("hop knows %s", strings.Join(agents.Names(), " and "))
			}
			folders, err := machine.ProgramFolders(name)
			if err != nil {
				return err
			}
			if gateway != "" && !strings.HasPrefix(gateway, "https://") && !strings.HasPrefix(gateway, "http://") {
				return errors.New("the address must begin with https://")
			}
			ask := "API key: "
			if name == "claude" {
				ask = "API key, or the token of `claude setup-token`: "
			}
			key, err := readSecret(ask)
			if err != nil {
				return err
			}
			if err := machine.AddLogin(peer, name, agents.Login{Key: key, URL: gateway}, folders); err != nil {
				return err
			}
			fmt.Printf("Agents can use %s now, and can't see the key. They can spend with it, so set a limit at the provider.\n", name)
			return nil
		}}
	forPeer(c, &peer)
	c.Flags().StringVar(&gateway, "url", "", "address of a gateway to use in place of the provider")
	return c
}

func logoutCommand() *cobra.Command {
	return &cobra.Command{Use: "logout <claude|codex>", Short: "Delete a key of hop login", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return machine.DropLogin(args[0]) }}
}
