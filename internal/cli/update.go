package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// updateThere replaces the hop that others start on the machine. What runs goes
// on, because each job has a process of its own.
const updateThere = client.Install + `
PATH="$PATH:$HOME/.local/bin:/usr/local/bin" # hop 0.4 did not add its own folder
hop=$(command -v hop) || { echo "hop can't find itself there; update it on the machine" >&2; exit 1; }
hop=$(readlink -f "$hop" 2>/dev/null || echo "$hop")
case $hop in */Cellar/hop/*) echo "Homebrew installed hop there; run brew upgrade hop on that machine" >&2; exit 1 ;; esac
HOP_INSTALL=$(dirname "$hop")
export HOP_INSTALL
install_hop ` + client.InstallScript

func updateCommand() *cobra.Command {
	return &cobra.Command{Use: "update [<machine>[,<machine>...]|all]", Aliases: []string{"upgrade"}, Short: "Get the newest hop, here or on your machines",
		Long:    "Get the newest hop, here or on your machines. It checks the checksum, and what runs goes on.\nOn a machine, this needs full rights; without them, its owner runs `hop update` there.",
		Example: "  hop update\n  hop update box", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return updateHere(cmd)
			}
			targets, err := chosenMachines(args[0])
			if err != nil {
				return err
			}
			var problems []error
			for _, t := range targets {
				if len(targets) > 1 {
					fmt.Println(t.Name + ":")
				}
				var i proto.Info
				err := client.AskMachine(cmd.Context(), t.Name, proto.Request{Op: "info", Quick: true}, &i)
				if err == nil && i.Mode != "full" {
					err = fmt.Errorf("this computer has no full rights on %s; run `hop update` there", t.Name)
				}
				if err == nil {
					err = follow(t, proto.Request{Op: "start", Command: proto.Shell(updateThere)}, runOptions{}, nil)
				}
				problems = append(problems, err)
			}
			return errors.Join(problems...)
		}}
}

// updateOnWindows says how to update the hop.exe at this path.
func updateOnWindows(exe string) string {
	path := strings.ToLower(filepath.ToSlash(exe))
	switch {
	case strings.Contains(path, "/scoop/"):
		return "Scoop installed this hop; run `scoop update hop`"
	case strings.Contains(path, "/winget/"):
		return "winget installed this hop; run `winget upgrade TheAlphaOnes.hop`"
	}
	return "take the new hop.exe from https://github.com/TheAlphaOnes/hop/releases/latest, and put it in the place of this one"
}

func updateHere(cmd *cobra.Command) error {
	exe, err := os.Executable()
	if runtime.GOOS == "windows" { // a program that runs can't be replaced there
		return errors.New(updateOnWindows(exe))
	}
	if store.Brewed(exe) {
		return errors.New("Homebrew installed this hop; run `brew upgrade hop`")
	}
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	if filepath.Base(exe) != "hop" {
		return fmt.Errorf("this program is %s, and the installer would put the new one beside it as hop", exe)
	}
	c := exec.CommandContext(cmd.Context(), "/bin/sh", "-c", client.Install+"install_hop "+client.InstallScript)
	if runtime.GOOS == "android" {
		c = exec.CommandContext(cmd.Context(), "sh", c.Args[1:]...)
	}
	c.Env = append(os.Environ(), "HOP_INSTALL="+filepath.Dir(exe))
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return errors.New("hop was not updated")
	}
	return nil
}
