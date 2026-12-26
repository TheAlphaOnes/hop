package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	maxFile        = 4 << 20
	maxCommand     = 128 << 10
	maxHostCommand = 8 << 10 // a person has to read it
	maxPending     = 10      // for each computer
)

// runGate answers one request. sshd starts it, and tells with the key of the
// connection who is asking.
func runGate(pairID, peerID string, stdin io.Reader, stdout io.Writer) {
	in, out := bufio.NewReaderSize(stdin, 64<<10), &lines{w: stdout}
	if err := gate(pairID, peerID, in, out); err != nil {
		out.send(Frame{Error: asProblem(err)})
	}
}

func gate(pairID, peerID string, in *bufio.Reader, out *lines) error {
	timer := time.AfterFunc(30*time.Second, func() { os.Exit(1) }) // nobody says anything
	line, err := readLine(in)
	timer.Stop()
	if err != nil {
		return problem(badRequest, "this key only works with hop")
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return problem(badRequest, "this key only works with hop")
	}
	if req.V != protocolVersion {
		p := problem(wrongVersion, "hop on this machine (%s) speaks another version of the protocol; update hop on both computers", version)
		p.Supported = []int{protocolVersion}
		return p
	}
	if pairID != "" {
		if req.Op != "pair" {
			return problem(forbidden, "this code can only be used to pair")
		}
		if err := pair(pairID, req); err != nil {
			return err
		}
		return ok(out, struct{}{})
	}

	s, err := loadState()
	if err != nil {
		return err
	}
	peer, known := s.Peers[peerID]
	if !known {
		return problem(noAccess, "this computer no longer has access")
	}
	c := &visit{state: s, peer: peerID, grant: s.grantOf(peerID), who: peer.Name + " (" + peerID + ")", in: in, out: out}
	handler, known := map[string]func(Request) error{
		"unpair": c.unpair, "info": c.info, "list": c.files, "read": c.files, "write": c.files,
		"start": c.start, "attach": c.attach, "sessions": c.sessions, "logs": c.logs, "stop": c.stop,
	}[req.Op]
	if !known {
		return problem(badRequest, "unknown request")
	}
	// No record, no action. The keeper notes how a session ended.
	if err := audit(c.who, req.Op, describe(req), "asked"); err != nil {
		return fmt.Errorf("can't write the log, so nothing was done: %w", err)
	}
	if err := handler(req); err != nil {
		audit(c.who, req.Op, describe(req), "refused or failed: "+err.Error())
		return err
	}
	return nil
}

func describe(req Request) string {
	switch req.Op {
	case "start":
		d := quoteCommand(req.Command)
		if req.Agent != nil {
			d = fmt.Sprintf("%s: %q", req.Agent.Name, req.Agent.Task)
		}
		if len(req.Logins) > 0 {
			d += " [logins: " + strings.Join(req.Logins, " ") + "]"
		}
		if req.Host {
			d = "[host] " + d
		}
		if len(req.Env) > 0 { // never the values
			names := make([]string, 0, len(req.Env))
			for n := range req.Env {
				names = append(names, n)
			}
			slices.Sort(names)
			d += " [variables: " + strings.Join(names, " ") + "]"
		}
		return d
	case "attach", "logs", "stop":
		return req.Session
	}
	return req.Path
}

// quoteCommand shows a command so that a person sees each argument as it is.
func quoteCommand(command []string) string {
	if len(command) == 3 && command[0] == "/bin/sh" && command[1] == "-c" {
		return fmt.Sprintf("sh: %q", command[2])
	}
	parts := make([]string, len(command))
	for i, a := range command {
		parts[i] = fmt.Sprintf("%q", a)
	}
	return strings.Join(parts, " ")
}

func ok(out *lines, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return out.send(Frame{OK: b})
}

func pair(id string, req Request) error {
	pub, err := cleanPublicKey(req.Key)
	if err != nil {
		return problem(badRequest, "%v", err)
	}
	name := req.Client
	if !nameRe.MatchString(name) {
		name = "computer"
	}
	peerID := randomID()
	err = updateState(func(s *State) error {
		expires, ok := s.Pairs[id]
		if !ok {
			return problem(noAccess, "this code was already used")
		}
		if time.Now().After(expires) {
			return problem(noAccess, "this code has expired; run `hop share` again")
		}
		p := Peer{Name: name, Added: time.Now().UTC()}
		if _, direct := s.PairKeys[id]; direct {
			p.Key = strings.Fields(pub)[1]
			for _, other := range s.Peers {
				if other.Key == p.Key {
					return problem(badRequest, "this key is in use already")
				}
			}
		} else {
			line, err := gateLine("peer", peerID, pub, time.Time{})
			if err != nil {
				return err
			}
			if err := editAuthorizedKeys(s.AuthorizedKeys, line, "hop-pair-"+id); err != nil {
				return err
			}
		}
		delete(s.Pairs, id)
		delete(s.PairKeys, id)
		s.Peers[peerID] = p
		return nil
	})
	if err != nil {
		return err
	}
	return audit(name+" ("+peerID+")", "pair", "", "paired")
}

// revoke takes the right away first. What fails after that can't give it back.
func revoke(id string) error {
	keys := ""
	err := updateState(func(s *State) error {
		if _, ok := s.Peers[id]; !ok {
			return fmt.Errorf("there is no paired computer %q", id)
		}
		if s.Peers[id].Key == "" {
			keys = s.AuthorizedKeys
		}
		delete(s.Peers, id)
		for k, a := range s.Approvals {
			if a.Peer == id {
				delete(s.Approvals, k)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	stopped := stopAll(id)
	if keys == "" { // it came in directly, so SSH knows nothing about it
		return stopped
	}
	err = updateState(func(*State) error { return editAuthorizedKeys(keys, "", "hop-peer-"+id) })
	return errors.Join(stopped, err)
}

// stopAll ends the sessions of one computer, or of all if peer is empty.
func stopAll(peer string) error {
	all, err := allRecords(peer)
	for _, r := range all {
		if r.lives() {
			err = errors.Join(err, stopSession(r.ID))
		}
	}
	return err
}

// visit is one request of a paired computer.
type visit struct {
	state *State
	peer  string
	who   string
	grant Grant
	in    *bufio.Reader
	out   *lines
}

func (c *visit) unpair(Request) error {
	if err := revoke(c.peer); err != nil {
		return err
	}
	return ok(c.out, struct{}{})
}

// Info is the answer to info.
type Info struct {
	Name     string   `json:"name"`
	System   string   `json:"system"`
	Arch     string   `json:"arch"`
	Hop      string   `json:"hop"`
	Mode     string   `json:"mode"`
	Network  bool     `json:"network"`
	Folder   string   `json:"folder"`
	Hosts    []string `json:"hosts,omitempty"`
	Logins   []string `json:"logins,omitempty"`
	Read     []string `json:"read,omitempty"`
	Sandbox  string   `json:"sandbox,omitempty"` // why there is none
	Sessions int      `json:"sessions"`
	Limits   struct {
		Sessions int   `json:"sessions"`
		Seconds  int   `json:"seconds"`
		Output   int64 `json:"output"`
	} `json:"limits"`
	Load string `json:"load"` // for people
}

func (c *visit) info(Request) error {
	host, _ := os.Hostname()
	i := Info{Name: host, System: runtime.GOOS, Arch: runtime.GOARCH, Hop: version,
		Mode: c.grant.Mode, Network: c.grant.Network, Folder: c.state.Workspace, Read: c.grant.Read, Hosts: c.grant.Hosts, Logins: c.grant.Logins}
	if err := sandboxReady(); err != nil {
		i.Sandbox = err.Error()
	}
	mine, err := allRecords(c.peer)
	if err != nil {
		return err
	}
	for _, r := range mine {
		if r.lives() {
			i.Sessions++
		}
	}
	i.Limits.Sessions, i.Limits.Seconds, i.Limits.Output = c.grant.Limits.maxSessions(), int(c.grant.Limits.maxTime().Seconds()), c.grant.Limits.maxOutput()
	// Names of programs only. Their arguments can hold secrets.
	top := "ps -Ao pid,pcpu,pmem,comm -r | head -11"
	if runtime.GOOS == "linux" {
		top = "free -h; echo; ps -eo pid,pcpu,pmem,comm --sort=-pcpu | head -11"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "uptime; echo; df -h /; echo; "+top)
	cmd.Env = append(os.Environ(), "PATH="+cleanPath)
	cmd.WaitDelay = time.Second
	load, _ := cmd.CombinedOutput()
	i.Load = strings.TrimSpace(strings.ToValidUTF8(string(load), "?"))
	return ok(c.out, i)
}

var errRights = errors.New("the rights changed")

// start begins again when the owner changes the rights in the middle, so that
// what runs always has the rights of the moment in which it began.
func (c *visit) start(req Request) error {
	for range 5 {
		if err := c.startOnce(req); !errors.Is(err, errRights) {
			return err
		}
		s, err := loadState()
		if err != nil {
			return err
		}
		if _, known := s.Peers[c.peer]; !known {
			return problem(noAccess, "this computer no longer has access")
		}
		c.state, c.grant = s, s.grantOf(c.peer)
	}
	return problem(unavailable, "the owner is changing the rights; ask again")
}

func (c *visit) startOnce(req Request) error {
	if req.ID == "" {
		req.ID = longID()
	} else if !sessionRe.MatchString(req.ID) {
		return problem(badRequest, "an id has 16 to 64 hex digits")
	}
	if c.grant.Mode != ModeSandbox && c.grant.Mode != ModeHost {
		return problem(forbidden, "this machine is read-only; its owner can run `hop mode sandbox` on it")
	}
	folder, err := c.folder()
	if err != nil {
		return err
	}
	rec := Record{ID: req.ID, Peer: c.peer}
	if req.Agent != nil {
		if err := c.useAgent(&req, &rec, folder); err != nil {
			return err
		}
	}
	if len(req.Command) == 0 || req.Command[0] == "" {
		return problem(badRequest, "there is no command")
	}
	size := 0
	for _, a := range req.Command {
		size += len(a) + 1
		if strings.ContainsRune(a, 0) {
			return problem(badRequest, "the command has a zero byte in it")
		}
	}
	switch {
	case size > maxCommand:
		return problem(badRequest, "the command is too long")
	case strings.HasPrefix(req.Command[0], "-"):
		// The program that makes the sandbox could take it for an option.
		return problem(badRequest, "a command can't begin with a dash")
	case req.Keep < 0 || req.Timeout < 0:
		return problem(badRequest, "a time can't be negative")
	case req.Host && len(req.Logins) > 0:
		return problem(forbidden, "a login is only for the sandbox")
	}
	if err := c.checkLogins(req.Logins); err != nil {
		return err
	}
	if err := checkEnv(req.Env); err != nil {
		return err
	}
	dir := folder
	if req.Host && req.Dir == "" {
		if dir, err = os.UserHomeDir(); err != nil { // agents can't change files there
			return err
		}
	} else if req.Dir != "" {
		if dir, err = subfolder(folder, req.Dir); err != nil {
			return err
		}
	}
	limit := c.grant.Limits.maxTime()
	timeout := time.Duration(req.Timeout) * time.Second
	if timeout == 0 || timeout > limit {
		timeout = limit
	}
	spec := Spec{ID: req.ID, Peer: c.peer, Who: c.who, Command: req.Command, Folder: folder, Dir: dir, Env: req.Env,
		Host: req.Host, Input: req.Input, Network: c.grant.Network, Keep: min(time.Duration(req.Keep)*time.Second, timeout),
		Timeout: timeout, MaxOutput: c.grant.Limits.maxOutput(), Hosts: c.grant.Hosts, Logins: req.Logins}
	for _, p := range c.grant.Read {
		if r, err := realPath(p); err == nil && checkShared(r, false) == nil {
			spec.Read = append(spec.Read, r)
		}
	}
	rec.Command, rec.Dir, rec.Host, rec.State, rec.Started = req.Command, dir, req.Host, stateStarting, time.Now().UTC()

	// The same start can come twice, when the first answer was lost.
	if old, err := loadRecord(req.ID); err == nil && old.Peer == c.peer {
		if !slices.Equal(old.Command, rec.Command) || old.Dir != rec.Dir || old.Host != rec.Host {
			return problem(badRequest, "this id belongs to another command")
		}
		return attach(req.ID, 0, false, c.in, c.out.w)
	}
	if req.Host {
		if err := c.mayUseHost(req, dir); err != nil {
			return err
		}
	} else if err := proveSandbox(); err != nil {
		return problem(unavailable, "%v", err)
	}
	fresh := false
	err = updateState(func(s *State) error {
		if _, ok := s.Peers[c.peer]; !ok {
			return problem(noAccess, "this computer no longer has access")
		}
		if !reflect.DeepEqual(s.grantOf(c.peer), c.grant) {
			return errRights
		}
		fresh, err = makeSession(rec, c.grant.Limits.maxSessions())
		return err
	})
	if err != nil {
		return err
	}
	if fresh {
		if err := startKeeper(spec); err != nil {
			os.RemoveAll(sessionPath(req.ID))
			return err
		}
	}
	return attach(req.ID, 0, false, c.in, c.out.w)
}

func (c *visit) mayUseHost(req Request, dir string) error {
	if c.grant.Mode != ModeHost {
		return problem(forbidden, "commands outside the sandbox are off; the owner can run `hop mode host` on this machine")
	}
	if len(req.Env) > 0 {
		// A changed PATH would make another command of the approved one.
		return problem(forbidden, "a command outside the sandbox can't get variables")
	}
	if len(quoteCommand(req.Command)) > maxHostCommand {
		return problem(badRequest, "the command is too long to be approved by a person")
	}
	return needApproval(Approval{Peer: c.peer, Command: req.Command, Dir: dir, Input: req.Input})
}

func (a Approval) same(b Approval) bool {
	return a.Peer == b.Peer && slices.Equal(a.Command, b.Command) && a.Dir == b.Dir && a.Input == b.Input
}

// needApproval returns nil once for a command that the owner approved.
func needApproval(want Approval) error {
	set, err := loadSettings()
	if err != nil {
		return err
	}
	var wait error
	err = updateState(func(s *State) error {
		pending := 0
		for id, a := range s.Approvals {
			if time.Now().After(a.Expires) {
				delete(s.Approvals, id)
				continue
			}
			if a.same(want) {
				if a.Approved {
					delete(s.Approvals, id)
					return nil
				}
				wait = approvalError(id)
				return nil
			}
			if a.Peer == want.Peer {
				pending++
			}
		}
		if pending >= maxPending {
			return problem(overLimit, "too many commands are waiting for approval")
		}
		id := randomID()
		want.Expires = time.Now().Add(set.minutes("approval-minutes"))
		s.Approvals[id] = want
		wait = approvalError(id)
		return nil
	})
	if err != nil {
		return err
	}
	return wait
}

// allow says yes to what the owner has seen, and to nothing that took its place.
func allow(id string, seen Approval) error {
	return updateState(func(s *State) error {
		now, ok := s.Approvals[id]
		if !ok || !now.same(seen) {
			return errors.New("it is no longer waiting")
		}
		now.Approved = true
		s.Approvals[id] = now
		return nil
	})
}

func approvalError(id string) error {
	p := problem(approvalRequired, "needs approval: the owner must run `hop approve %s` on that machine within 10 minutes; then send the same command again", id)
	p.Approval = id
	return p
}

// mine gives a session of this computer. Those of others don't exist for it.
func (c *visit) mine(id string) (Record, error) {
	r, err := loadRecord(id)
	if err == nil && r.Peer != c.peer {
		err = problem(notFound, "there is no session %q", id)
	}
	return r, err
}

func (c *visit) attach(req Request) error {
	if _, err := c.mine(req.Session); err != nil {
		return err
	}
	return attach(req.Session, req.From, req.Watch, c.in, c.out.w)
}

func (c *visit) sessions(Request) error {
	all, err := allRecords(c.peer)
	if err != nil {
		return err
	}
	if all == nil {
		all = []Record{}
	}
	return ok(c.out, map[string]any{"sessions": all})
}

// logs gives the output so far, and takes the session from nobody.
func (c *visit) logs(req Request) error {
	r, err := c.mine(req.Session)
	if err != nil {
		return err
	}
	pos, err := sendOutput(r.ID, req.From, req.Max, c.out.send)
	if err != nil {
		return err
	}
	return ok(c.out, map[string]any{"session": r, "pos": pos})
}

func (c *visit) stop(req Request) error {
	if _, err := c.mine(req.Session); err != nil {
		return err
	}
	if err := stopSession(req.Session); err != nil {
		return err
	}
	return ok(c.out, struct{}{})
}

func (c *visit) folder() (string, error) {
	f, err := realPath(c.state.Workspace)
	if err != nil {
		return "", problem(unavailable, "the shared folder is missing: %v", err)
	}
	return f, checkShared(f, true)
}

// subfolder follows links, and refuses one that leads out of the shared folder.
func subfolder(folder, dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(folder, dir)
	}
	// One answer for all, so that nobody can ask what else is on the machine.
	none := problem(notFound, "there is no folder %q in the shared folder", dir)
	r, err := realPath(dir)
	if err != nil {
		return "", none
	}
	if !inside(folder, r) {
		return "", none
	}
	if st, err := os.Stat(r); err != nil || !st.IsDir() {
		return "", none
	}
	return r, nil
}

// File is one entry of a list.
type File struct {
	Name     string    `json:"name"`
	Kind     string    `json:"kind"` // file, folder, link, other
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

const maxList = 5000

// files works through os.Root, so links can't lead out of the shared folder.
func (c *visit) files(req Request) error {
	folder, err := c.folder()
	if err != nil {
		return err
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
			return problem(forbidden, "%v", err)
		}
	}
	switch req.Op {
	case "write":
		if c.grant.Mode == ModeRead {
			return problem(forbidden, "this machine is read-only")
		}
		err = writeFile(root, path, req.Data)
	case "read":
		var data []byte
		if data, err = readFile(root, path); err == nil {
			return ok(c.out, map[string]any{"data": data})
		}
	default:
		var files []File
		more := false
		if files, more, err = listFiles(root, path); err == nil {
			return ok(c.out, map[string]any{"files": files, "more": more})
		}
	}
	var p *Problem
	switch {
	case err == nil:
		return ok(c.out, struct{}{})
	case errors.As(err, &p):
		return p
	case errors.Is(err, os.ErrNotExist):
		return problem(notFound, "%v", err)
	}
	return problem(forbidden, "%v", err)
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
		return nil, problem(badRequest, "%q is not a normal file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err == nil && len(data) > maxFile {
		err = problem(overLimit, "the file is larger than %d MB; use a command for it", maxFile>>20)
	}
	return data, err
}

// writeFile replaces the file at once, so nobody sees half of it.
func writeFile(root *os.Root, path string, data []byte) error {
	if len(data) > maxFile {
		return problem(overLimit, "the file is larger than %d MB; use a command for it", maxFile>>20)
	}
	mode := os.FileMode(0o644)
	if st, err := root.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return problem(badRequest, "%q is not a normal file", path)
		}
		mode = st.Mode().Perm()
	}
	if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(path), ".hop-"+longID())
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

func listFiles(root *os.Root, path string) ([]File, bool, error) {
	d, st, err := open(root, path)
	if err != nil {
		return nil, false, err
	}
	defer d.Close()
	if !st.IsDir() {
		return nil, false, problem(badRequest, "%q is not a folder", path)
	}
	entries, err := d.ReadDir(maxList + 1)
	if err != nil && err != io.EOF {
		return nil, false, err
	}
	more := len(entries) > maxList
	files := []File{}
	for _, e := range entries[:min(len(entries), maxList)] {
		f := File{Name: e.Name(), Kind: "other"}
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
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	return files, more, nil
}
