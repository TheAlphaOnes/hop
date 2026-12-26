package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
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
)

type shareOptions struct {
	Address, Name, Dir, AuthorizedKeys string
	Port                               int
	Direct                             bool
	Listen                             string // for a direct connection
	Life                               time.Duration
}

// fill takes what was not said from the settings.
func (o *shareOptions) fill(directSaid bool) error {
	set, err := loadSettings()
	if err != nil {
		return err
	}
	if !directSaid {
		o.Direct = set.get("connect") == viaDirect
	}
	if o.Name == "" {
		o.Name = set.get("name")
	}
	if o.Address == "" {
		o.Address = set.get("address")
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
	host, port, err := net.SplitHostPort(set.get("listen"))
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
	return checkListen(o.Listen)
}

func tailscaleBin() string {
	for _, p := range []string{"tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"} {
		if f, err := exec.LookPath(p); err == nil {
			return f
		}
	}
	return ""
}

func tailscaleJSON(v any, args ...string) error {
	bin := tailscaleBin()
	if bin == "" {
		return errors.New("no tailscale")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(out, v)
}

// tailscaleSelf gives this machine's names and addresses in Tailscale.
func tailscaleSelf() (name string, ips []string) {
	var st struct {
		BackendState string
		Self         struct {
			DNSName      string
			TailscaleIPs []string
		}
	}
	if tailscaleJSON(&st, "status", "--json") != nil || st.BackendState != "Running" {
		return "", nil
	}
	return strings.TrimSuffix(st.Self.DNSName, "."), st.Self.TailscaleIPs
}

func localIP() string {
	// Nothing is sent: this only asks the system which address it would use.
	c, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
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

func share(o shareOptions) (Code, error) {
	var c Code
	tsName, tsIPs := tailscaleSelf()
	if o.Address == "" {
		if o.Address = tsName; o.Address == "" {
			o.Address = localIP()
		}
		if o.Address == "" {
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
		via = viaDirect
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
	if o.Name == "" {
		o.Name, _ = os.Hostname()
		o.Name, _, _ = strings.Cut(o.Name, ".")
	}
	_, once, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return c, err
	}
	c = Code{ID: randomID(), Name: o.Name, User: u.Username, Address: o.Address, Port: o.Port, HostKey: key, Seed: once.Seed(), Via: via}
	if err := c.validate(); err != nil {
		return c, err
	}
	pub, err := publicLine(once)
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
		ws, err := realPath(s.Workspace)
		if err != nil {
			return err
		}
		if err := checkShared(ws, true); err != nil {
			return err
		}
		s.Workspace = ws
		if first && proveSandbox() == nil {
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
			}
		}
		s.Pairs[c.ID] = expires.UTC()
		if o.Direct {
			return nil
		}
		return editAuthorizedKeys(s.AuthorizedKeys, line, old...)
	})
}
