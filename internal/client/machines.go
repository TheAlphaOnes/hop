// Package client is the side of the agent: the machines that it knows, and the
// connections to them. It must work with a machine that tells lies.
package client

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// MachineEntry is a machine in a list.
type MachineEntry struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	Via     string `json:"via"` // direct or ssh
	// Also has the other addresses of the machine, as host:port.
	Also []string `json:"also,omitempty"`
	// Seen is when it last answered this computer.
	Seen time.Time `json:"seen,omitzero"`
}

// Entry is the machine as a list has it.
func (t Target) Entry() MachineEntry {
	return MachineEntry{Name: t.Name, Address: t.Address, Port: t.Port, User: t.User, Via: cmp.Or(t.Via, "ssh"), Also: t.Also, Seen: lastSeen(t.Name)}
}

func MachineList() ([]MachineEntry, error) {
	all, err := loadMachines()
	list := []MachineEntry{}
	for name, m := range all {
		list = append(list, Target{Name: name, Machine: m}.Entry())
	}
	slices.SortFunc(list, func(a, b MachineEntry) int {
		if a.Name < b.Name {
			return -1
		}
		return 1
	})
	return list, err
}

func keyPath(name string) string { return filepath.Join(store.Home, "keys", name) }

func knownHostPath(name string) string { return filepath.Join(store.Home, "keys", name+".host") }

// Target is a machine together with the keys for it.
type Target struct {
	Name, key, hostFile string
	Machine
	fresh bool // don't use a connection that is there, because it may be dead
}

func FindMachine(name string) (Target, error) {
	machines, err := loadMachines()
	if err != nil {
		return Target{}, err
	}
	m, ok := machines[name]
	if !ok {
		return Target{}, proto.NewProblem(proto.NotFound, "there is no machine %q; see `hop list`", name)
	}
	return Target{Name: name, key: keyPath(name), hostFile: knownHostPath(name), Machine: m}, nil
}

func forgetMachine(name string) error {
	return UpdateMachines(func(all map[string]Machine) error {
		if _, ok := all[name]; !ok {
			return fmt.Errorf("there is no machine %q", name)
		}
		delete(all, name)
		os.Remove(keyPath(name))
		os.Remove(knownHostPath(name))
		forgetRoute(name)
		os.Remove(routeLockPath(name))
		os.Remove(seenPath(name))
		return nil
	})
}

// Machine is one computer that this one can control.
type Machine struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	Via     string `json:"via,omitempty"` // direct, or nothing for SSH
	// Also has more addresses of the same machine, as host:port, in the order
	// in which they are tried. All have the same key and the same way in.
	Also []string `json:"also,omitempty"`
}

func machinesPath() string { return filepath.Join(store.Home, "machines.json") }

func loadMachines() (map[string]Machine, error) {
	m := map[string]Machine{}
	err := store.LoadJSON(machinesPath(), &m)
	return m, err
}

func UpdateMachines(fn func(map[string]Machine) error) error {
	unlock, err := store.Lock("machines")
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
	return store.SaveJSON(machinesPath(), m)
}
