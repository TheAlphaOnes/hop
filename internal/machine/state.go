//go:build linux || darwin

// Package machine is the controlled side: who may come in, what they may do, and
// the gate that checks each request. Nothing that a client says is trusted.
package machine

import (
	"path/filepath"
	"time"

	"github.com/TheAlphaOnes/hop/internal/store"
)

type Peer struct {
	Name  string    `json:"name"`
	Added time.Time `json:"added"`
	Grant *Grant    `json:"grant,omitempty"` // instead of the one of the machine
	Code  string    `json:"code,omitempty"`  // id of the code that it used
	Key   string    `json:"key,omitempty"`   // for direct connections. With SSH, it is in authorized_keys
	Under string    `json:"under,omitempty"` // the computer that let it in, see under.go
}

type Approval struct {
	Peer     string    `json:"peer"`
	Command  []string  `json:"command"`
	Dir      string    `json:"dir"`
	Input    bool      `json:"input,omitempty"`
	Terminal bool      `json:"terminal,omitempty"`
	Approved bool      `json:"approved"`
	Denied   bool      `json:"denied,omitempty"`
	Expires  time.Time `json:"expires"`
}

// State belongs to the controlled machine.
type State struct {
	Grant
	ModeChosen     bool                 `json:"mode_chosen,omitempty"` // by the owner, so that hop share leaves it
	Workspace      string               `json:"workspace"`
	AuthorizedKeys string               `json:"authorized_keys"`
	Pairs          map[string]time.Time `json:"pairs,omitempty"`
	PairKeys       map[string]string    `json:"pair_keys,omitempty"`  // of codes for direct connections
	PairModes      map[string]string    `json:"pair_modes,omitempty"` // of codes that give a mode of their own
	PairUnder      map[string]string    `json:"pair_under,omitempty"` // of codes that a computer made for another one
	Peers          map[string]Peer      `json:"peers,omitempty"`
	Approvals      map[string]Approval  `json:"approvals,omitempty"`
}

func statePath() string { return filepath.Join(store.Home, "machine.json") }

func LoadState() (*State, error) {
	s := &State{}
	if err := store.LoadJSON(statePath(), s); err != nil {
		return nil, err
	}
	if s.Mode == "" {
		s.Mode = ModeRead
	}
	if s.Pairs == nil {
		s.Pairs = map[string]time.Time{}
	}
	if s.PairModes == nil {
		s.PairModes = map[string]string{}
	}
	if s.PairUnder == nil {
		s.PairUnder = map[string]string{}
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
	unlock, err := store.Lock("machine")
	if err != nil {
		return err
	}
	defer unlock()
	s, err := LoadState()
	if err != nil {
		return err
	}
	if err := fn(s); err != nil {
		return err
	}
	return store.SaveJSON(statePath(), s)
}
