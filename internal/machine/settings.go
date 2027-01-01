//go:build linux || darwin

package machine

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/notify"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// setting is one thing that the owner can change with hop config. Rights are
// not here: they belong to hop mode, which can differ for each computer.
type setting struct {
	Name, standard, Help string
	check                func(string) error
}

var SettingList = []setting{
	{"connect", keys.Direct, "how `hop share` lets computers in: direct (QUIC, needs only hop), or ssh", func(v string) error {
		if v != "ssh" && v != keys.Direct {
			return errors.New("use ssh or direct")
		}
		return nil
	}},
	{"name", "", "name of this machine in new codes (empty: the name of the computer)", func(v string) error {
		if v != "" && !keys.NameRe.MatchString(v) {
			return errors.New("use letters, digits, dots and dashes")
		}
		return nil
	}},
	{"address", "", "IP or domain of this machine in new codes, or several with commas (empty: found by itself)", func(v string) error {
		if v != "" && !GoodAddresses(v) {
			return errors.New("use an IP or a domain, without the port")
		}
		return nil
	}},
	{"listen", ":4670", "where hop listens for direct connections, such as :4670 or 192.168.1.5:4670", CheckListen},
	{"autostart", "on", "whether hop starts by itself after a restart, to listen (`hop share`) and for jobs with --restart: on or off", func(v string) error {
		if v != "on" && v != "off" {
			return errors.New("use on or off")
		}
		return nil
	}},
	{"ssh-port", "22", "port of the SSH server of this machine", Between(1, 65535)},
	{"code-minutes", "10", "how long a pairing code works", Between(1, 60)},
	{"notify", "", "where to tell you that a job is over or a command waits: an address of ntfy, or a webhook of Slack or Discord", func(v string) error {
		if v == "" {
			return nil
		}
		return notify.Check(v)
	}},
	{"notify-after", "60", "only tell about jobs that ran for this many seconds", Between(0, 86400)},
	{"approval-minutes", "10", "how long an agent's question for host rights waits, and your yes counts", Between(1, 60)},
}

func Between(low, high int) func(string) error {
	return func(v string) error {
		if n, err := strconv.Atoi(v); err != nil || n < low || n > high {
			return fmt.Errorf("use a number from %d to %d", low, high)
		}
		return nil
	}
}

func CheckListen(v string) error {
	host, port, err := net.SplitHostPort(v)
	if err != nil || host != "" && net.ParseIP(host) == nil {
		return errors.New("use :port or IP:port")
	}
	return Between(1, 65535)(port)
}

func FindSetting(name string) (setting, error) {
	var names []string
	for _, s := range SettingList {
		if s.Name == name {
			return s, nil
		}
		names = append(names, s.Name)
	}
	return setting{}, fmt.Errorf("there is no setting %q; there are: %s", name, strings.Join(names, ", "))
}

// settings has only what the owner changed.
type settings map[string]string

func settingsPath() string { return filepath.Join(store.Home, "settings.json") }

func LoadSettings() (settings, error) {
	all := settings{}
	if err := store.LoadJSON(settingsPath(), &all); err != nil {
		return nil, err
	}
	for name, v := range all { // the file can be edited by hand
		s, err := FindSetting(name)
		if err == nil {
			err = s.check(v)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", settingsPath(), name, err)
		}
	}
	return all, nil
}

func (all settings) Get(name string) string {
	if v, ok := all[name]; ok {
		return v
	}
	s, err := FindSetting(name)
	if err != nil {
		panic(err)
	}
	return s.standard
}

func (all settings) number(name string) int {
	n, _ := strconv.Atoi(all.Get(name)) // checked when loading
	return n
}

func (all settings) minutes(name string) time.Duration {
	return time.Duration(all.number(name)) * time.Minute
}

// OwnName is how this machine calls itself.
func (all settings) OwnName() string {
	if name := all.Get("name"); name != "" {
		return name
	}
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	if runtime.GOOS == "android" && name == "localhost" { // they all say that
		return "phone"
	}
	return name
}

func ChangeSetting(name, value string) error {
	return updateSettings(name, func(all settings, s setting) error {
		if err := s.check(value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		all[name] = value
		return nil
	})
}

func ResetSetting(name string) error {
	return updateSettings(name, func(all settings, _ setting) error {
		delete(all, name)
		return nil
	})
}

func updateSettings(name string, change func(settings, setting) error) error {
	s, err := FindSetting(name)
	if err != nil {
		return err
	}
	unlock, err := store.Lock("settings")
	if err != nil {
		return err
	}
	defer unlock()
	all, err := LoadSettings()
	if err != nil {
		return err
	}
	if err := change(all, s); err != nil {
		return err
	}
	return store.SaveJSON(settingsPath(), all)
}

// GoodAddresses says whether a list with commas has at least one address, and
// nothing else.
func GoodAddresses(v string) bool {
	all := SplitAddresses(v)
	return len(all) > 0 && !slices.ContainsFunc(all, func(a string) bool { return !keys.AddrRe.MatchString(a) })
}
