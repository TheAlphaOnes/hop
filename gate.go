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
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Request is the one JSON line that the client sends through SSH.
type Request struct {
	Op      string `json:"op"` // pair, unpair, info, run, read, write, list
	Key     string `json:"key,omitempty"`
	Client  string `json:"client,omitempty"`
	Command string `json:"command,omitempty"`
	Host    bool   `json:"host,omitempty"` // run outside the sandbox
	Path    string `json:"path,omitempty"`
	Data    []byte `json:"data,omitempty"`
	Timeout int    `json:"timeout,omitempty"` // seconds
}

// Frame is one JSON line of the answer. The last one has Done or Error.
type Frame struct {
	Out   []byte `json:"out,omitempty"`
	Err   []byte `json:"err,omitempty"`
	Done  bool   `json:"done,omitempty"`
	Code  int    `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

const (
	maxRequest     = 8 << 20
	maxFile        = 4 << 20
	defaultTimeout = 10 * time.Minute
	maxTimeout     = time.Hour
	approvalLife   = 10 * time.Minute
	maxPending     = 20
)

type frames struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func (f *frames) send(fr Frame) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enc.Encode(fr)
}

type outWriter struct{ f *frames }
type errWriter struct{ f *frames }

func (w outWriter) Write(p []byte) (int, error) { w.f.send(Frame{Out: p}); return len(p), nil }
func (w errWriter) Write(p []byte) (int, error) { w.f.send(Frame{Err: p}); return len(p), nil }

func runGate(pairID, peerID string, in io.Reader, out io.Writer) {
	f := &frames{enc: json.NewEncoder(out)}
	code, err := gate(pairID, peerID, in, f)
	if err != nil {
		f.send(Frame{Error: err.Error()})
		return
	}
	f.send(Frame{Done: true, Code: code})
}

func gate(pairID, peerID string, in io.Reader, f *frames) (int, error) {
	r := bufio.NewReader(in)
	line, err := bufio.NewReader(io.LimitReader(r, maxRequest)).ReadBytes('\n')
	if err != nil {
		return 0, errors.New("this key only works with hop")
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return 0, errors.New("bad request")
	}
	if pairID != "" {
		if req.Op != "pair" {
			return 0, errors.New("this code can only be used to pair")
		}
		return 0, pair(pairID, req, f)
	}

	s, err := loadState()
	if err != nil {
		return 0, err
	}
	peer, ok := s.Peers[peerID]
	if !ok {
		return 0, errors.New("this computer no longer has access")
	}
	who := peer.Name + " (" + peerID + ")"
	detail := req.Path
	if req.Op == "run" {
		detail = req.Command
		if req.Host {
			detail = "[host] " + detail
		}
	}
	// No record, no action.
	if err := audit(who, req.Op, detail, "asked"); err != nil {
		return 0, fmt.Errorf("can't write the log, so nothing was done: %w", err)
	}
	// The client keeps its side open. When it closes, the work stops.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { io.Copy(io.Discard, r); cancel() }()

	code, err := handle(ctx, s, peerID, req, f)
	outcome := "exit " + strconv.Itoa(code)
	if err != nil {
		outcome = "refused or failed: " + err.Error()
	}
	audit(who, req.Op, detail, outcome)
	return code, err
}

func pair(id string, req Request, f *frames) error {
	pub, err := cleanPublicKey(req.Key)
	if err != nil {
		return err
	}
	name := req.Client
	if !nameRe.MatchString(name) {
		name = "computer"
	}
	peerID := randomID()
	err = updateState(func(s *State) error {
		expires, ok := s.Pairs[id]
		if !ok {
			return errors.New("this code was already used")
		}
		if time.Now().After(expires) {
			return errors.New("this code has expired; run `hop share` again")
		}
		line, err := gateLine("peer", peerID, pub, time.Time{})
		if err != nil {
			return err
		}
		if err := editAuthorizedKeys(s.AuthorizedKeys, line, "hop-pair-"+id); err != nil {
			return err
		}
		delete(s.Pairs, id)
		s.Peers[peerID] = Peer{Name: name, Added: time.Now().UTC()}
		return nil
	})
	if err != nil {
		return err
	}
	return audit(name+" ("+peerID+")", "pair", "", "paired")
}

func revoke(id string) error {
	return updateState(func(s *State) error {
		if _, ok := s.Peers[id]; !ok {
			return fmt.Errorf("there is no paired computer %q", id)
		}
		if err := editAuthorizedKeys(s.AuthorizedKeys, "", "hop-peer-"+id); err != nil {
			return err
		}
		delete(s.Peers, id)
		for k, a := range s.Approvals {
			if a.Peer == id {
				delete(s.Approvals, k)
			}
		}
		return nil
	})
}

func handle(ctx context.Context, s *State, peerID string, req Request, f *frames) (int, error) {
	switch req.Op {
	case "unpair":
		return 0, revoke(peerID)
	case "info":
		return info(ctx, s, f)
	case "run":
		return runCommand(ctx, s, peerID, req, f)
	case "read", "write", "list":
		return 0, files(s, req, f)
	}
	return 0, fmt.Errorf("unknown request %q", req.Op)
}

func info(ctx context.Context, s *State, f *frames) (int, error) {
	host, _ := os.Hostname()
	fmt.Fprintf(outWriter{f}, "name: %s\nsystem: %s/%s\nmode: %s\nnetwork in sandbox: %t\nshared folder: %s\n",
		host, runtime.GOOS, runtime.GOARCH, s.Mode, s.Network, s.Workspace)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	top := "ps -Ao pid,pcpu,pmem,comm -r | head -11"
	if runtime.GOOS == "linux" {
		top = "free -h; echo; ps -eo pid,pcpu,pmem,comm --sort=-pcpu | head -11"
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "echo; uptime; echo; df -h /; echo; "+top)
	return execute(ctx, cmd, f)
}

func runCommand(ctx context.Context, s *State, peerID string, req Request, f *frames) (int, error) {
	if strings.TrimSpace(req.Command) == "" {
		return 0, errors.New("there is no command")
	}
	if s.Mode != ModeSandbox && s.Mode != ModeHost {
		return 0, errors.New("this machine is read-only; its owner can run `hop mode sandbox` on it")
	}
	ws, err := workspace(s)
	if err != nil {
		return 0, err
	}
	timeout := defaultTimeout
	if req.Timeout > 0 {
		timeout = min(time.Duration(req.Timeout)*time.Second, maxTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if req.Host {
		if s.Mode != ModeHost {
			return 0, errors.New("commands outside the sandbox are off; the owner can run `hop mode host` on this machine")
		}
		if err := needApproval(peerID, req.Command, ws); err != nil {
			return 0, err
		}
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", req.Command)
		cmd.Dir = ws
		cmd.Env = append(os.Environ(), "PATH="+cleanPath)
	} else if cmd, err = sandboxed(ctx, req.Command, ws, ws, s.Network); err != nil {
		return 0, err
	}
	code, err := execute(ctx, cmd, f)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 0, fmt.Errorf("stopped, because it took longer than %s", timeout)
	}
	return code, err
}

func execute(ctx context.Context, cmd *exec.Cmd, f *frames) (int, error) {
	cmd.Stdout, cmd.Stderr = outWriter{f}, errWriter{f}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // whatever it left running
	}
	if ctx.Err() != nil {
		return 0, errors.New("stopped")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if st, ok := exit.Sys().(syscall.WaitStatus); ok && st.Signaled() {
			return 128 + int(st.Signal()), nil
		}
		return exit.ExitCode(), nil
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return 0, nil
	}
	return 0, err
}

// needApproval returns nil once for a command that the owner approved.
func needApproval(peerID, command, dir string) error {
	var wait error
	err := updateState(func(s *State) error {
		pending := 0
		for id, a := range s.Approvals {
			if time.Now().After(a.Expires) {
				delete(s.Approvals, id)
				continue
			}
			if a.Peer == peerID && a.Command == command && a.Dir == dir {
				if a.Approved {
					delete(s.Approvals, id)
					return nil
				}
				wait = approvalError(id)
				return nil
			}
			pending++
		}
		if pending >= maxPending {
			return errors.New("too many commands are waiting for approval")
		}
		id := randomID()
		s.Approvals[id] = Approval{Peer: peerID, Command: command, Dir: dir, Expires: time.Now().Add(approvalLife)}
		wait = approvalError(id)
		return nil
	})
	if err != nil {
		return err
	}
	return wait
}

func approvalError(id string) error {
	return fmt.Errorf("needs approval: the owner must run `hop approve %s` on that machine within 10 minutes; then send the same command again", id)
}

func workspace(s *State) (string, error) {
	ws, err := realPath(s.Workspace)
	if err != nil {
		return "", fmt.Errorf("the shared folder is missing: %w", err)
	}
	return ws, checkWorkspace(ws)
}

// files works through os.Root, so links can't lead out of the shared folder.
func files(s *State, req Request, f *frames) error {
	ws, err := workspace(s)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(ws)
	if err != nil {
		return err
	}
	defer root.Close()
	path := req.Path
	if path == "" {
		path = "."
	}
	if filepath.IsAbs(path) {
		if path, err = filepath.Rel(ws, path); err != nil {
			return err
		}
	}
	switch req.Op {
	case "write":
		if s.Mode == ModeRead {
			return errors.New("this machine is read-only")
		}
		if len(req.Data) > maxFile {
			return errors.New("the file is too large")
		}
		if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return root.WriteFile(path, req.Data, 0o644)
	case "read":
		// Stat first: opening a named pipe would hang.
		st, err := root.Stat(path)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return errors.New("this is not a normal file")
		}
		if st.Size() > maxFile {
			return errors.New("the file is too large")
		}
		b, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		outWriter{f}.Write(b)
		return nil
	default:
		d, err := root.Open(path)
		if err != nil {
			return err
		}
		defer d.Close()
		entries, err := d.ReadDir(2000)
		if err != nil && err != io.EOF {
			return err
		}
		var b strings.Builder
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() {
				name += "/"
			}
			b.WriteString(name + "\n")
		}
		outWriter{f}.Write([]byte(b.String()))
		return nil
	}
}
