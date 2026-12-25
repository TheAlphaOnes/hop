package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	ModeRead    = "read-only"
	ModeSandbox = "sandbox"
	ModeHost    = "host"
)

// hopHome is where hop keeps its files. The --home flag changes it.
var hopHome string

type Peer struct {
	Name  string    `yaml:"name"`
	Added time.Time `yaml:"added"`
}

type Approval struct {
	Peer     string    `yaml:"peer"`
	Command  string    `yaml:"command"`
	Dir      string    `yaml:"dir"`
	Approved bool      `yaml:"approved"`
	Expires  time.Time `yaml:"expires"`
}

// State belongs to the controlled machine.
type State struct {
	Mode           string               `yaml:"mode"`
	Network        bool                 `yaml:"network"`
	Workspace      string               `yaml:"workspace"`
	AuthorizedKeys string               `yaml:"authorized_keys"`
	Pairs          map[string]time.Time `yaml:"pairs,omitempty"`
	Peers          map[string]Peer      `yaml:"peers,omitempty"`
	Approvals      map[string]Approval  `yaml:"approvals,omitempty"`
}

// Machine is one computer that this one can control.
type Machine struct {
	Address string `yaml:"address"`
	Port    int    `yaml:"port"`
	User    string `yaml:"user"`
}

func statePath() string    { return filepath.Join(hopHome, "machine.yaml") }
func machinesPath() string { return filepath.Join(hopHome, "machines.yaml") }

func lock(name string) (func(), error) {
	if err := os.MkdirAll(hopHome, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(hopHome, name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// writeAtomic never leaves a half-written file behind.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".hop-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func loadYAML(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func saveYAML(path string, v any) error {
	b, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	return writeAtomic(path, b, 0o600)
}

func loadState() (*State, error) {
	s := &State{}
	if err := loadYAML(statePath(), s); err != nil {
		return nil, err
	}
	if s.Mode == "" {
		s.Mode = ModeRead
	}
	if s.Pairs == nil {
		s.Pairs = map[string]time.Time{}
	}
	if s.Peers == nil {
		s.Peers = map[string]Peer{}
	}
	if s.Approvals == nil {
		s.Approvals = map[string]Approval{}
	}
	return s, nil
}

// updateState saves only when fn succeeds.
func updateState(fn func(*State) error) error {
	unlock, err := lock("machine")
	if err != nil {
		return err
	}
	defer unlock()
	s, err := loadState()
	if err != nil {
		return err
	}
	if err := fn(s); err != nil {
		return err
	}
	return saveYAML(statePath(), s)
}

func loadMachines() (map[string]Machine, error) {
	m := map[string]Machine{}
	err := loadYAML(machinesPath(), &m)
	return m, err
}

func updateMachines(fn func(map[string]Machine) error) error {
	unlock, err := lock("machines")
	if err != nil {
		return err
	}
	defer unlock()
	m, err := loadMachines()
	if err != nil {
		return err
	}
	if err := fn(m); err != nil {
		return err
	}
	return saveYAML(machinesPath(), m)
}

type LogEntry struct {
	Time    time.Time `json:"time"`
	Peer    string    `json:"peer"`
	Op      string    `json:"op"`
	Detail  string    `json:"detail,omitempty"`
	Outcome string    `json:"outcome"`
}

func audit(peer, op, detail, outcome string) error {
	b, err := json.Marshal(LogEntry{time.Now().UTC(), peer, op, detail, outcome})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(hopHome, "log.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

func inside(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func realPath(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// checkWorkspace refuses a folder through which an agent could change hop
// itself or read SSH keys.
func checkWorkspace(ws string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	for _, p := range []string{hopHome, exe, home, filepath.Join(home, ".ssh")} {
		r, err := realPath(p)
		if errors.Is(err, os.ErrNotExist) {
			r = p
		} else if err != nil {
			return err
		}
		if inside(ws, r) {
			return fmt.Errorf("%s can't be shared, because %s is inside it; choose a smaller folder", ws, r)
		}
	}
	for _, p := range []string{hopHome, filepath.Join(home, ".ssh")} {
		if r, err := realPath(p); err == nil && inside(r, ws) {
			return fmt.Errorf("%s can't be shared, because it is inside %s", ws, r)
		}
	}
	return nil
}
