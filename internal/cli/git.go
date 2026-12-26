package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// gitHelper is the name under which git starts hop for hop:// addresses.
const gitHelper = "git-remote-hop"

// The first push to a folder that is not there makes the repository, and shows
// its files. Only git may write to the standard output.
const receivePack = `[ -e "$1" ] || { git init -q -- "$1" && git -C "$1" config receive.denyCurrentBranch updateInstead; } >&2 || exit
git receive-pack "$1"
code=$?
git -C "$1" rev-parse -q --verify HEAD >/dev/null 2>&1 || {
  branch=$(git -C "$1" for-each-ref --count=1 --format='%(refname:short)' refs/heads)
  [ -z "$branch" ] || git -C "$1" checkout -q "$branch" --
} >/dev/null 2>&1
exit $code`

// serveGit speaks with git as gitremote-helpers(7) says. git does the rest.
func serveGit(address string) error {
	address = strings.TrimPrefix(address, "hop://")
	machine, folder, found := strings.Cut(address, "/")
	if folder = strings.Trim(folder, "/"); !found || folder == "" || strings.HasPrefix(folder, "-") {
		return errors.New("write the address as hop://machine/folder")
	}
	t, err := client.FindMachine(machine)
	if err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadString('\n')
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var command []string
		switch line = strings.TrimSpace(line); line {
		case "":
			return nil
		case "capabilities":
			fmt.Print("connect\n\n")
			continue
		case "connect git-upload-pack":
			command = []string{"git", "upload-pack", folder}
		case "connect git-receive-pack":
			command = append(proto.Shell(receivePack), "sh", folder)
		default:
			return fmt.Errorf("git asked for %q, which hop does not know", line)
		}
		fmt.Print("\n")
		return follow(t, proto.Request{Op: "start", Command: command, Input: true, Keep: int(client.KeepLost.Seconds())}, runOptions{raw: true}, in)
	}
}

func gitCommand() *cobra.Command {
	return &cobra.Command{Use: "git", Short: "Let git use your machines: git push hop://machine/folder main", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			link := filepath.Join(filepath.Dir(exe), gitHelper)
			if runtime.GOOS == "windows" {
				// Links to a name need special rights there. This one is to the
				// file, so it is made again after an update of hop.
				link += ".exe"
				if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				err = os.Link(exe, link)
			} else {
				err = os.Symlink(exe, link)
			}
			if err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			if _, err := exec.LookPath(gitHelper); err != nil {
				return fmt.Errorf("made %s, but its folder is not in your PATH, so git can't find it", link)
			}
			fmt.Println("git knows your machines now:\n\n  git push hop://machine/folder main\n  git clone hop://machine/folder")
			return nil
		}}
}
