package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	ModeRead    = "read-only"
	ModeSandbox = "sandbox"
	ModeHost    = "host"
)

// hopHome is where hop keeps its files. The --home flag changes it.
var hopHome string

// Grant is what a computer may do here.
type Grant struct {
	Mode    string   `json:"mode"`
	Network bool     `json:"network"`
	Read    []string `json:"read,omitempty"` // folders with programs, which the sandbox can read
	Limits  Limits   `json:"limits,omitempty"`
	Hosts   []string `json:"hosts,omitempty"`  // that the sandbox can reach without network
	Logins  []string `json:"logins,omitempty"` // agents that may use a key of hop login
}

// Limits that are 0 get a default.
type Limits struct {
	Sessions int `json:"sessions,omitempty"`  // at the same time
	Hours    int `json:"hours,omitempty"`     // for one session
	OutputMB int `json:"output_mb,omitempty"` // for one session
}

func or(n, standard int) int {
	if n > 0 {
		return n
	}
	return standard
}

func (l Limits) maxSessions() int       { return or(l.Sessions, 16) }
func (l Limits) maxTime() time.Duration { return time.Duration(or(l.Hours, 24)) * time.Hour }
func (l Limits) maxOutput() int64       { return int64(or(l.OutputMB, 256)) << 20 }

type Peer struct {
	Name  string    `json:"name"`
	Added time.Time `json:"added"`
	Grant *Grant    `json:"grant,omitempty"` // instead of the one of the machine
	Key   string    `json:"key,omitempty"`   // for direct connections. With SSH, it is in authorized_keys
}

type Approval struct {
	Peer     string    `json:"peer"`
	Command  []string  `json:"command"`
	Dir      string    `json:"dir"`
	Input    bool      `json:"input,omitempty"`
	Approved bool      `json:"approved"`
	Expires  time.Time `json:"expires"`
}

// State belongs to the controlled machine.
type State struct {
	Grant
	Workspace      string               `json:"workspace"`
	AuthorizedKeys string               `json:"authorized_keys"`
	Pairs          map[string]time.Time `json:"pairs,omitempty"`
	PairKeys       map[string]string    `json:"pair_keys,omitempty"` // of codes for direct connections
	Peers          map[string]Peer      `json:"peers,omitempty"`
	Approvals      map[string]Approval  `json:"approvals,omitempty"`
}

func (s *State) grantOf(peerID string) Grant {
	if p, ok := s.Peers[peerID]; ok && p.Grant != nil {
		return *p.Grant
	}
	return s.Grant
}

// Machine is one computer that this one can control.
type Machine struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	Via     string `json:"via,omitempty"` // direct, or nothing for SSH
}

func statePath() string    { return filepath.Join(hopHome, "machine.json") }
func machinesPath() string { return filepath.Join(hopHome, "machines.json") }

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

func loadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func saveJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(b, '\n'), 0o600)
}

func loadState() (*State, error) {
	s := &State{}
	if err := loadJSON(statePath(), s); err != nil {
		return nil, err
	}
	if s.Mode == "" {
		s.Mode = ModeRead
	}
	if s.Pairs == nil {
		s.Pairs = map[string]time.Time{}
	}
	if s.PairKeys == nil {
		s.PairKeys = map[string]string{}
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
	return saveJSON(statePath(), s)
}

func loadMachines() (map[string]Machine, error) {
	m := map[string]Machine{}
	err := loadJSON(machinesPath(), &m)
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
	return saveJSON(machinesPath(), m)
}

type LogEntry struct {
	Time    time.Time `json:"time"`
	Peer    string    `json:"peer"`
	Op      string    `json:"op"`
	Detail  string    `json:"detail,omitempty"`
	Outcome string    `json:"outcome"`
}

const maxLogText = 4 << 10

func shorten(s string) string {
	if len(s) <= maxLogText {
		return s
	}
	return strings.ToValidUTF8(s[:maxLogText], "") + fmt.Sprintf(" [... %d bytes, sha256 %x]", len(s), sha256.Sum256([]byte(s)))
}

func logPath() string { return filepath.Join(hopHome, "log.jsonl") }

func audit(peer, op, detail, outcome string) error {
	b, err := json.Marshal(LogEntry{time.Now().UTC(), peer, op, shorten(detail), shorten(outcome)})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

func inside(parent, child string) bool {
	if runtime.GOOS == "darwin" { // its file system ignores the case
		parent, child = strings.ToLower(parent), strings.ToLower(child)
	}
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

// checkShared refuses a folder with which an agent could change hop itself,
// read keys, or plant something that the system starts later.
func checkShared(dir string, writable bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	at := func(p ...string) string { return filepath.Join(append([]string{home}, p...)...) }
	never := []string{hopHome, at(".ssh"), at(".gnupg"), at(".aws"), at(".config", "gh"), at("Library", "Keychains")}
	above := append([]string{home}, never...)
	if writable {
		above = append(above, exe)
		never = append(never, at("Library", "LaunchAgents"), at(".config"), at("bin"), at(".local", "bin"), at(".claude"), at(".codex"))
	}
	real := func(p string) string {
		if r, err := realPath(p); err == nil {
			return r
		}
		return p
	}
	for _, p := range above {
		if r := real(p); inside(dir, r) {
			return problem(forbidden, "%s can't be shared, because %s is inside it; choose a smaller folder", dir, r)
		}
	}
	for _, p := range never {
		if r := real(p); inside(r, dir) {
			return problem(forbidden, "%s can't be shared, because it is inside %s", dir, r)
		}
	}
	return nil
}
