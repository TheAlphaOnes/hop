package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/store"
	"github.com/TheAlphaOnes/hop/skills"
)

// skillPath is where an agent looks for the skills of its user.
func skillPath(agent string) (string, error) {
	home, err := os.UserHomeDir()
	folder := map[string]string{"claude": ".claude", "codex": ".agents"}[agent]
	if folder == "" {
		return "", fmt.Errorf("hop doesn't know where %q has its skills; use claude or codex, or save what `hop skill` prints", agent)
	}
	return filepath.Join(home, folder, "skills", "hop", "SKILL.md"), err
}

func hasSkill(agent string) bool {
	path, err := skillPath(agent)
	if err != nil {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && bytes.Equal(b, skills.Hop)
}

func installSkill(agent string) (string, error) {
	path, err := skillPath(agent)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return path, store.WriteAtomic(path, skills.Hop, 0o644)
}

func skillCommand() *cobra.Command {
	return &cobra.Command{Use: "skill [claude|codex]...", Short: "Teach an agent to use hop: install its skill, or print it",
		Example: "  hop skill claude codex     again after an update of hop\n  hop skill                  prints it, for other agents",
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				_, err := os.Stdout.Write(skills.Hop)
				return err
			}
			var problems []error
			for _, agent := range args {
				path, err := installSkill(agent)
				if err == nil {
					fmt.Println("Installed", path)
				}
				problems = append(problems, err)
			}
			return errors.Join(problems...)
		}}
}
