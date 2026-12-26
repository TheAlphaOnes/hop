package machine

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/store"
)

type ShareOptions struct {
	Address, Name, Dir, AuthorizedKeys string
	Mode                               string // of the computer that uses the code; empty for that of all
	Port                               int
	Direct                             bool
	Listen                             string // for a direct connection
	Life                               time.Duration
}

// Fill takes what was not said from the settings.
func (o *ShareOptions) Fill(directSaid bool) error {
	set, err := LoadSettings()
	if err != nil {
		return err
	}
	if !directSaid {
		o.Direct = set.Get("connect") == keys.Direct
	}
	if o.Name == "" {
		o.Name = set.Get("name")
	}
	if o.Address == "" {
		o.Address = set.Get("address")
	}
	if o.Name == "" {
		o.Name, _ = os.Hostname()
		o.Name, _, _ = strings.Cut(o.Name, ".")
		if runtime.GOOS == "android" && o.Name == "localhost" { // they all say that
			o.Name = "phone"
		}
	}
	o.Life = set.minutes("code-minutes")
	if !o.Direct {
		if o.Port == 0 {
			o.Port = set.number("ssh-port")
		}
		return nil
	}
	if o.AuthorizedKeys != "" {
		return errors.New("--authorized-keys is only for SSH")
	}
	host, port, err := net.SplitHostPort(set.Get("listen"))
	if err != nil {
		return err
	}
	if o.Port == 0 {
		o.Port, _ = strconv.Atoi(port)
	}
	if ip := net.ParseIP(host); o.Address == "" && ip != nil && !ip.IsUnspecified() {
		o.Address = host
	}
	o.Listen = net.JoinHostPort(host, strconv.Itoa(o.Port))
	return CheckListen(o.Listen)
}

// OwnAddress is where others probably reach this machine, or empty.
func OwnAddress() string {
	if name, _ := tailscaleSelf(); name != "" {
		return name
	}
	return localIP()
}

// WaitForPairing waits until somebody uses a code, and gives the name of that
// computer. The name is empty when the code was not used in time.
func WaitForPairing(ctx context.Context, code string) (string, error) {
	for {
		s, err := LoadState()
		if err != nil {
			return "", err
		}
		for _, p := range s.Peers {
			if p.Code == code {
				return p.Name, nil
			}
		}
		if expires, waits := s.Pairs[code]; !waits || time.Now().After(expires) {
			return "", nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func hostKey(port int) (string, error) {
	out, _ := exec.Command("ssh-keyscan", "-T", "5", "-t", "ed25519", "-p", strconv.Itoa(port), "127.0.0.1").Output()
	for _, line := range strings.Split(string(out), "\n") {
		if p := strings.Fields(line); len(p) >= 3 && p[1] == "ssh-ed25519" {
			return p[2], nil
		}
	}
	hint := "sudo systemctl enable --now ssh"
	if runtime.GOOS == "darwin" {
		hint = "System Settings > General > Sharing > Remote Login"
	}
	return "", fmt.Errorf("SSH doesn't answer on port %d; turn it on first: %s\nOr use hop without SSH: hop share --direct", port, hint)
}

func Share(o ShareOptions) (keys.Code, error) {
	var c keys.Code
	if o.Mode != "" {
		if err := checkMode(o.Mode); err != nil {
			return c, err
		}
	}
	tsName, tsIPs := tailscaleSelf()
	if o.Address == "" {
		if o.Address = OwnAddress(); o.Address == "" {
			return c, errors.New("can't find this machine's address; give one with --address")
		}
	}
	overTailscale := o.Address == tsName || strings.HasSuffix(o.Address, ".ts.net")
	for _, ip := range tsIPs {
		overTailscale = overTailscale || ip == o.Address
	}
	if overTailscale && o.Port == 22 && !o.Direct {
		var prefs struct{ RunSSH bool }
		if tailscaleJSON(&prefs, "debug", "prefs") == nil && prefs.RunSSH {
			return c, errors.New("Tailscale SSH is on, and it would skip hop's limits; turn it off with `tailscale set --ssh=false`, or use another --address")
		}
	}
	var key, via string
	var err error
	if o.Direct {
		via = keys.Direct
		key, err = startServing(o.Listen)
	} else {
		key, err = hostKey(o.Port)
	}
	if err != nil {
		return c, err
	}
	u, err := user.Current()
	if err != nil {
		return c, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return c, err
	}
	_, once, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return c, err
	}
	c = keys.Code{ID: proto.RandomID(), Name: o.Name, User: u.Username, Address: o.Address, Port: o.Port, HostKey: key, Seed: once.Seed(), Via: via}
	if err := c.Validate(); err != nil {
		return c, err
	}
	pub, err := keys.PublicLine(once)
	if err != nil {
		return c, err
	}
	expires := time.Now().Add(o.Life)
	line, err := gateLine("pair", c.ID, pub, expires)
	if err != nil {
		return c, err
	}
	return c, updateState(func(s *State) error {
		first := s.Workspace == ""
		if o.Dir != "" {
			s.Workspace = o.Dir
		} else if first {
			s.Workspace = filepath.Join(home, "hop-workspace")
		}
		if err := os.MkdirAll(s.Workspace, 0o700); err != nil {
			return err
		}
		ws, err := store.RealPath(s.Workspace)
		if err != nil {
			return err
		}
		if err := checkShared(ws, true); err != nil {
			return err
		}
		s.Workspace = ws
		switch {
		case !first || s.ModeChosen:
		case sandbox.InContainer(): // it is the wall already, and mostly allows no other
			s.Mode = ModeFull
		case sandbox.Prove() == nil:
			s.Mode = ModeSandbox
		}
		if o.Direct {
			s.PairKeys[c.ID] = strings.Fields(pub)[1]
		} else if o.AuthorizedKeys != "" {
			if s.AuthorizedKeys, err = filepath.Abs(o.AuthorizedKeys); err != nil {
				return err
			}
		} else if s.AuthorizedKeys == "" {
			s.AuthorizedKeys = filepath.Join(home, ".ssh", "authorized_keys")
		}
		var old []string
		for id, t := range s.Pairs {
			if time.Now().After(t) {
				old = append(old, "hop-pair-"+id)
				delete(s.Pairs, id)
				delete(s.PairKeys, id)
				delete(s.PairModes, id)
			}
		}
		s.Pairs[c.ID] = expires.UTC()
		if o.Mode != "" {
			s.PairModes[c.ID] = o.Mode
		}
		if o.Direct {
			return nil
		}
		return editAuthorizedKeys(s.AuthorizedKeys, line, old...)
	})
}
