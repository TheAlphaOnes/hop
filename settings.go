package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// setting is one thing that the owner can change with hop config. Rights are
// not here: they belong to hop mode, which can differ for each computer.
type setting struct {
	name, standard, help string
	check                func(string) error
}

var settingList = []setting{
	{"connect", "ssh", "how `hop share` lets computers in: ssh, or direct (only hop, no SSH)", func(v string) error {
		if v != "ssh" && v != viaDirect {
			return errors.New("use ssh or direct")
		}
		return nil
	}},
	{"name", "", "name of this machine in new codes (empty: the name of the computer)", func(v string) error {
		if v != "" && !nameRe.MatchString(v) {
			return errors.New("use letters, digits, dots and dashes")
		}
		return nil
	}},
	{"address", "", "IP or domain of this machine in new codes (empty: found by itself)", func(v string) error {
		if v != "" && !addrRe.MatchString(v) {
			return errors.New("use an IP or a domain, without the port")
		}
		return nil
	}},
	{"listen", ":4670", "where hop listens for direct connections, such as :4670 or 192.168.1.5:4670", checkListen},
	{"ssh-port", "22", "port of the SSH server of this machine", between(1, 65535)},
	{"code-minutes", "10", "how long a pairing code works", between(1, 60)},
	{"approval-minutes", "10", "how long an agent's question for host rights waits, and your yes counts", between(1, 60)},
}

func between(low, high int) func(string) error {
	return func(v string) error {
		if n, err := strconv.Atoi(v); err != nil || n < low || n > high {
			return fmt.Errorf("use a number from %d to %d", low, high)
		}
		return nil
	}
}

func checkListen(v string) error {
	host, port, err := net.SplitHostPort(v)
	if err != nil || host != "" && net.ParseIP(host) == nil {
		return errors.New("use :port or IP:port")
	}
	return between(1, 65535)(port)
}

func findSetting(name string) (setting, error) {
	var names []string
	for _, s := range settingList {
		if s.name == name {
			return s, nil
		}
		names = append(names, s.name)
	}
	return setting{}, fmt.Errorf("there is no setting %q; there are: %s", name, strings.Join(names, ", "))
}

// settings has only what the owner changed.
type settings map[string]string

func settingsPath() string { return filepath.Join(hopHome, "settings.json") }

func loadSettings() (settings, error) {
	all := settings{}
	if err := loadJSON(settingsPath(), &all); err != nil {
		return nil, err
	}
	for name, v := range all { // the file can be edited by hand
		s, err := findSetting(name)
		if err == nil {
			err = s.check(v)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", settingsPath(), name, err)
		}
	}
	return all, nil
}

func (all settings) get(name string) string {
	if v, ok := all[name]; ok {
		return v
	}
	s, err := findSetting(name)
	if err != nil {
		panic(err)
	}
	return s.standard
}

func (all settings) number(name string) int {
	n, _ := strconv.Atoi(all.get(name)) // checked when loading
	return n
}

func (all settings) minutes(name string) time.Duration {
	return time.Duration(all.number(name)) * time.Minute
}

func changeSetting(name, value string) error {
	return updateSettings(name, func(all settings, s setting) error {
		if err := s.check(value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		all[name] = value
		return nil
	})
}

func resetSetting(name string) error {
	return updateSettings(name, func(all settings, _ setting) error {
		delete(all, name)
		return nil
	})
}

func updateSettings(name string, change func(settings, setting) error) error {
	s, err := findSetting(name)
	if err != nil {
		return err
	}
	unlock, err := lock("settings")
	if err != nil {
		return err
	}
	defer unlock()
	all, err := loadSettings()
	if err != nil {
		return err
	}
	if err := change(all, s); err != nil {
		return err
	}
	return saveJSON(settingsPath(), all)
}

func configCommand() *cobra.Command {
	var reset bool
	c := &cobra.Command{Use: "config [setting] [value]", Short: "Show or change the settings of hop", Args: cobra.MaximumNArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if reset && len(args) != 1 {
				return errors.New("name one setting to reset")
			}
			if reset || len(args) == 2 {
				var err error
				if reset {
					err = resetSetting(args[0])
				} else {
					err = changeSetting(args[0], args[1])
				}
				if err != nil {
					return err
				}
				if args[0] == "listen" {
					fmt.Fprintln(os.Stderr, "It counts from the next `hop serve`. Computers that are paired already need the new port too: `hop address`.")
				}
			}
			all, err := loadSettings()
			if err != nil {
				return err
			}
			if len(args) > 0 {
				s, err := findSetting(args[0])
				if err != nil {
					return err
				}
				fmt.Println(all.get(s.name))
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, s := range settingList {
				v := all.get(s.name)
				if v == "" {
					v = "-"
				}
				if _, changed := all[s.name]; changed {
					v += " *"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", s.name, v, s.help)
			}
			if err := w.Flush(); err != nil {
				return err
			}
			fmt.Printf("\n* changed by you. Rights and limits are in `hop mode`.\n")
			return nil
		}}
	c.Flags().BoolVar(&reset, "reset", false, "back to the standard")
	return c
}

// addressCommand is for a machine that moved. Its key stays the same, so a wrong
// address can't lead to somebody else.
func addressCommand() *cobra.Command {
	return &cobra.Command{Use: "address <machine> <address[:port]>", Short: "Tell hop that a machine has a new address", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			address, port := args[1], 0
			if h, p, err := net.SplitHostPort(address); err == nil {
				if err := between(1, 65535)(p); err != nil {
					return err
				}
				address = h
				port, _ = strconv.Atoi(p)
			}
			if !addrRe.MatchString(address) {
				return fmt.Errorf("bad address %q", address)
			}
			err := updateMachines(func(all map[string]Machine) error {
				m, ok := all[args[0]]
				if !ok {
					return problem(notFound, "there is no machine %q; see `hop list`", args[0])
				}
				m.Address = address
				if port != 0 {
					m.Port = port
				}
				all[args[0]] = m
				return nil
			})
			if err != nil {
				return err
			}
			if err := askMachine(cmd.Context(), args[0], Request{Op: "info"}, nil); err != nil {
				return fmt.Errorf("saved, but it doesn't answer there: %w", err)
			}
			fmt.Printf("%s answers there\n", args[0])
			return nil
		}}
}
