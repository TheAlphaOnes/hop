//go:build linux || darwin

package machine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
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
	return ownAddresses(name, ips, localIP(), inWSL())
}

// inWSL says whether this Linux runs inside Windows.
func inWSL() bool {
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}

func ownAddresses(tailscaleName string, tailscaleIPs []string, local string, wsl bool) []string {
	var all []string
	if tailscaleName != "" {
		all = append(all, tailscaleName)
	}
	// The local one can be that of Tailscale, when all traffic goes through it.
	if local != "" && !(tailscaleName != "" && slices.Contains(tailscaleIPs, local)) {
		all = append(all, local)
	}
	// Its address is new after a restart, but Windows passes this one on. It comes
	// last, because large transfers get stuck on that way: github.com/TheAlphaOnes/hop/issues/7
	if wsl {
		all = append(all, "127.0.0.1")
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

// OnInternet says whether strangers may reach this address. A name that is not of
// Tailscale or the local network can lead anywhere.
func OnInternet(address string) bool {
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return strings.Contains(address, ".") && !strings.HasSuffix(address, ".ts.net") && !strings.HasSuffix(address, ".local")
	}
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !tailscaleNet.Contains(ip)
}

// tailscaleNet is for the inside of networks of providers, and Tailscale uses it.
var tailscaleNet = netip.MustParsePrefix("100.64.0.0/10")
