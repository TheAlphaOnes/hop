package machine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os/exec"
	"slices"
	"strings"
	"time"
)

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

// OwnAddresses are where others probably reach this machine: by its name in
// Tailscale, which works from anywhere, and then in the local network.
func OwnAddresses() []string {
	name, ips := tailscaleSelf()
	return ownAddresses(name, ips, localIP())
}

func ownAddresses(tailscaleName string, tailscaleIPs []string, local string) []string {
	var all []string
	if tailscaleName != "" {
		all = append(all, tailscaleName)
	}
	// The local one can be that of Tailscale, when all traffic goes through it.
	if local != "" && !(tailscaleName != "" && slices.Contains(tailscaleIPs, local)) {
		all = append(all, local)
	}
	return all
}

// SplitAddresses reads what a user gave for the addresses, with commas between them.
func SplitAddresses(s string) []string {
	var all []string
	for part := range strings.SplitSeq(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			all = append(all, part)
		}
	}
	return all
}
