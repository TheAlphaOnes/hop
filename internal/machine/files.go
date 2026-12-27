//go:build linux || darwin

package machine

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

func (c *visit) folder() (string, error) {
	f, err := store.RealPath(c.state.Workspace)
	if err != nil {
		return "", proto.NewProblem(proto.Unavailable, "the shared folder is missing: %v", err)
	}
	return f, checkShared(f, true)
}

// subfolder follows links, and refuses one that leads out of the shared folder.
func subfolder(folder, dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(folder, dir)
	}
	// One answer for all, so that nobody can ask what else is on the machine.
	none := proto.NewProblem(proto.NotFound, "there is no folder %q in the shared folder", dir)
	r, err := store.RealPath(dir)
	if err != nil {
		return "", none
	}
	if !store.Inside(folder, r) {
		return "", none
	}
	if st, err := os.Stat(r); err != nil || !st.IsDir() {
		return "", none
	}
	return r, nil
}

const maxList = 5000

// files works through os.Root, so links can't lead out of the shared folder.
func (c *visit) files(req proto.Request) error {
	folder, err := c.folder()
	if err != nil {
		return err
	}
	if c.grant.Mode == ModeFull && filepath.IsAbs(req.Path) {
		folder = "/"
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	path := req.Path
	if path == "" {
		path = "."
	}
	// Clean also drops a slash at the end, with which os.Root followed links to
	// the outside before Go 1.26.5.
	path = filepath.Clean(path)
	if filepath.IsAbs(path) {
		if path, err = filepath.Rel(folder, path); err != nil {
			return proto.NewProblem(proto.Forbidden, "%v", err)
		}
	}
	switch req.Op {
	case "write":
		if c.grant.Mode == ModeRead {
			return proto.NewProblem(proto.Forbidden, "this machine is read-only")
		}
		err = writeFile(root, path, req.Data)
	case "read":
		var data []byte
		if data, err = readFile(root, path); err == nil {
			return proto.SendOK(c.out, map[string]any{"data": data})
		}
	default:
		var files []proto.File
		more := false
		if files, more, err = listFiles(root, path); err == nil {
			return proto.SendOK(c.out, map[string]any{"files": files, "more": more})
		}
	}
	var p *proto.Problem
	switch {
	case err == nil:
		return proto.SendOK(c.out, struct{}{})
	case errors.As(err, &p):
		return p
	case errors.Is(err, os.ErrNotExist):
		return proto.NewProblem(proto.NotFound, "%v", err)
	}
	return proto.NewProblem(proto.Forbidden, "%v", err)
}

// open never waits, also not for a named pipe that an agent left there.
func open(root *os.Root, path string) (*os.File, os.FileInfo, error) {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, st, nil
}

func readFile(root *os.Root, path string) ([]byte, error) {
	f, st, err := open(root, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !st.Mode().IsRegular() {
		return nil, proto.NewProblem(proto.BadRequest, "%q is not a normal file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err == nil && len(data) > maxFile {
		err = proto.NewProblem(proto.OverLimit, "the file is larger than %d MB; use a command for it", maxFile>>20)
	}
	return data, err
}

// writeFile replaces the file at once, so nobody sees half of it.
func writeFile(root *os.Root, path string, data []byte) error {
	if len(data) > maxFile {
		return proto.NewProblem(proto.OverLimit, "the file is larger than %d MB; use a command for it", maxFile>>20)
	}
	mode := os.FileMode(0o644)
	if st, err := root.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return proto.NewProblem(proto.BadRequest, "%q is not a normal file", path)
		}
		mode = st.Mode().Perm()
	}
	if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(path), ".hop-"+proto.LongID())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Close())
	if err == nil {
		err = root.Rename(tmp, path)
	}
	if err != nil {
		root.Remove(tmp)
	}
	return err
}

func listFiles(root *os.Root, path string) ([]proto.File, bool, error) {
	d, st, err := open(root, path)
	if err != nil {
		return nil, false, err
	}
	defer d.Close()
	if !st.IsDir() {
		return nil, false, proto.NewProblem(proto.BadRequest, "%q is not a folder", path)
	}
	entries, err := d.ReadDir(maxList + 1)
	if err != nil && err != io.EOF {
		return nil, false, err
	}
	more := len(entries) > maxList
	files := []proto.File{}
	for _, e := range entries[:min(len(entries), maxList)] {
		f := proto.File{Name: e.Name(), Kind: "other"}
		switch {
		case e.IsDir():
			f.Kind = "folder"
		case e.Type().IsRegular():
			f.Kind = "file"
		case e.Type()&os.ModeSymlink != 0:
			f.Kind = "link"
		}
		if i, err := e.Info(); err == nil {
			f.Size, f.Modified = i.Size(), i.ModTime().UTC()
		}
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b proto.File) int { return strings.Compare(a.Name, b.Name) })
	return files, more, nil
}
