package proto

import (
	"fmt"
	"strings"
)

func BranchOf(session string) string { return "hop/" + session[:min(len(session), 12)] }

// QuoteCommand shows a command so that a person sees each argument as it is.
func QuoteCommand(command []string) string {
	if len(command) == 3 && command[0] == "/bin/sh" && command[1] == "-c" {
		return fmt.Sprintf("sh: %q", command[2])
	}
	parts := make([]string, len(command))
	for i, a := range command {
		parts[i] = fmt.Sprintf("%q", a)
	}
	return strings.Join(parts, " ")
}

func Shell(command string) []string { return []string{"/bin/sh", "-c", command} }
