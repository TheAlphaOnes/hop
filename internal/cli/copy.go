package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// smallFile fits into one request, which works on a read-only machine too.
const smallFile = 4 << 20

// saveInput replaces a file only when all of it is there.
const saveInput = `cat > "$1.hop-part" && mv -f -- "$1.hop-part" "$1"`

// place is a file here, or on a machine: box:folder/file.
type place struct{ machine, path string }

func parsePlace(s string) place {
	machine, p, found := strings.Cut(s, ":")
	drive := runtime.GOOS == "windows" && len(machine) == 1
	if !found || machine == "" || drive || strings.ContainsAny(machine, `/\`) {
		return place{path: s}
	}
	return place{machine, p}
}

func copyCommand() *cobra.Command {
	return &cobra.Command{Use: "copy <from> <to>", Aliases: []string{"cp"}, Short: "Copy a file to or from a machine", Args: cobra.ExactArgs(2),
		Long:    "Copy a file to or from a machine. A path there is in the shared folder, or anywhere with full rights.\nFor whole folders, use git or tar, as `hop skill` shows.",
		Example: "  hop copy data.csv box:data/\n  hop copy box:out/report.pdf .\n  hop copy box:app/config.yml -      shows it",
		RunE: func(cmd *cobra.Command, args []string) error {
			from, to := parsePlace(args[0]), parsePlace(args[1])
			switch {
			case from.machine != "" && to.machine == "":
				return download(cmd.Context(), from, to.path)
			case from.machine == "" && to.machine != "":
				return upload(cmd.Context(), from.path, to)
			}
			return errors.New("one of the two must be on a machine, such as box:data.csv")
		}}
}

func upload(ctx context.Context, from string, to place) error {
	if to.path == "" || strings.HasSuffix(to.path, "/") {
		to.path += filepath.Base(from)
	}
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a folder; use git or tar for it, as `hop skill` shows", from)
	}
	if info.Mode().IsRegular() && info.Size() <= smallFile {
		data, err := io.ReadAll(io.LimitReader(f, smallFile))
		if err != nil {
			return err
		}
		return client.AskMachine(ctx, to.machine, proto.Request{Op: "write", Path: to.path, Data: data}, nil)
	}
	t, err := client.FindMachine(to.machine)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := remoteCopy(t, saveInput, to.path, true, os.Stderr)
	var broken error
	go func() {
		if _, broken = io.Copy(r, f); broken != nil {
			cancel() // without the end of the input, so that no half file takes the place
			return
		}
		r.CloseInput()
	}()
	return finish(ctx, r, &broken)
}

func download(ctx context.Context, from place, to string) error {
	if from.path == "" || strings.HasSuffix(from.path, "/") {
		return errors.New("name one file; for a folder, use git or tar, as `hop skill` shows")
	}
	var file struct{ Data []byte }
	err := client.AskMachine(ctx, from.machine, proto.Request{Op: "read", Path: from.path}, &file)
	big := err != nil && proto.AsProblem(err).Code == proto.OverLimit
	if err != nil && !big {
		return err
	}
	get := func(w io.Writer) error {
		if !big {
			_, err := w.Write(file.Data)
			return err
		}
		t, err := client.FindMachine(from.machine)
		if err != nil {
			return err
		}
		return finish(ctx, remoteCopy(t, `cat -- "$1"`, from.path, false, w), nil)
	}
	if to == "-" {
		return get(screen(os.Stdout, false))
	}
	if info, err := os.Stat(to); err == nil && info.IsDir() || strings.HasSuffix(to, "/") {
		to = filepath.Join(to, path.Base(from.path))
	}
	part, err := os.CreateTemp(filepath.Dir(to), ".hop-*")
	if err != nil {
		return err
	}
	defer os.Remove(part.Name())
	err = errors.Join(get(part), part.Chmod(0o644), part.Close())
	if err != nil {
		return err
	}
	return os.Rename(part.Name(), to)
}

type remoteRun interface {
	io.Writer
	CloseInput()
	Run(context.Context) (proto.End, error)
	Stop() error
}

// remoteCopy runs a small script there, with the path as its argument. "./" keeps a
// name that begins with a dash from being an option.
func remoteCopy(t client.Target, script, file string, input bool, out io.Writer) remoteRun {
	if !path.IsAbs(file) {
		file = "./" + file
	}
	req := proto.Request{Op: "start", Command: append(proto.Shell(script), "sh", file), Input: input, Keep: int(client.KeepLost.Seconds())}
	return client.NewRemote(t, req, func(f proto.Frame) error {
		if _, err := screen(os.Stderr, false).Write(f.Err); err != nil {
			return err
		}
		_, err := out.Write(f.Out)
		return err
	})
}

func finish(ctx context.Context, r remoteRun, broken *error) error {
	end, err := r.Run(ctx)
	if ctx.Err() != nil {
		r.Stop()
		if broken != nil && *broken != nil {
			return *broken
		}
	}
	if err != nil {
		return err
	}
	if end.Reason != proto.EndExit || end.Code != 0 {
		return fmt.Errorf("the copy failed: %s", end)
	}
	return nil
}

func filesCommand() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "files <machine> [folder]", Short: "List a folder on a machine", Args: cobra.RangeArgs(1, 2),
		Example: "  hop files box myapp/src",
		RunE: func(cmd *cobra.Command, args []string) error {
			var l struct {
				Files []proto.File `json:"files"`
				More  bool         `json:"more"`
			}
			if err := client.AskMachine(cmd.Context(), args[0], proto.Request{Op: "list", Path: strings.Join(args[1:], "")}, &l); err != nil {
				return err
			}
			if asJSON {
				return printJSON(l)
			}
			for _, f := range l.Files {
				if f.Kind == "folder" {
					f.Name += "/"
				}
				fmt.Println(proto.Printable(f.Name))
			}
			if l.More {
				fmt.Fprintln(os.Stderr, "hop: there are more files, which are left out")
			}
			return nil
		}}
	jsonFlag(c, &asJSON)
	return c
}
