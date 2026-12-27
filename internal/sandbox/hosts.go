//go:build linux || darwin

package sandbox

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func reach(ctx context.Context, rules []string, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, proto.NewProblem(proto.BadRequest, "%q is not a host and a port", addr)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !slices.ContainsFunc(rules, func(r string) bool { return hostMatches(r, host, port) }) {
		return nil, proto.NewProblem(proto.Forbidden, "%s is not allowed; the owner of the machine can allow it with `hop network`", addr)
	}
	d := &net.Dialer{Timeout: 20 * time.Second}
	if _, err := netip.ParseAddr(host); err == nil { // the owner named this address
		return d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	err = proto.NewProblem(proto.Forbidden, "%s leads to a private address; the owner can allow that address itself", host)
	for _, ip := range ips {
		if !public(ip) {
			continue
		}
		var conn net.Conn
		// The address, not the name: another answer of the DNS can't change it.
		if conn, err = d.DialContext(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

var notPublic = func() []netip.Prefix {
	var all []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32"} {
		all = append(all, netip.MustParsePrefix(s))
	}
	return all
}()

// public leaves out the machine itself, the home network, Tailscale, and the
// place where clouds keep their keys.
func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(ip) })
}

var hostRe = regexp.MustCompile(`^(\*\.)?([a-z0-9_]([a-z0-9_-]{0,62})\.)+[a-z][a-z0-9-]{0,62}$`)

// CleanHost reads a rule: example.com, *.example.com, an address, and a port.
// Without a port it means 80 and 443.
func CleanHost(rule string) (string, error) {
	rule = strings.ToLower(strings.TrimSpace(rule))
	host, port := rule, ""
	if _, err := netip.ParseAddr(rule); err != nil {
		if h, p, err := net.SplitHostPort(rule); err == nil {
			host, port = h, p
			if n, err := net.LookupPort("tcp", p); err != nil || n == 0 {
				return "", fmt.Errorf("%q has no good port", rule)
			}
		}
	}
	host = strings.TrimSuffix(host, ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip = ip.Unmap(); ip.IsLoopback() || ip.IsUnspecified() {
			return "", fmt.Errorf("%s would be the sandbox's own network; use the address that this machine has in your network", rule)
		}
		host = ip.String()
	} else if !hostRe.MatchString(host) {
		return "", fmt.Errorf("%q is not a host; write it like github.com, *.github.com or 192.168.1.20:8080", rule)
	}
	if port == "" {
		return host, nil
	}
	return net.JoinHostPort(host, port), nil
}

func hostMatches(rule, host, port string) bool {
	want, wantPort := rule, ""
	if _, err := netip.ParseAddr(rule); err != nil {
		if h, p, err := net.SplitHostPort(rule); err == nil {
			want, wantPort = h, p
		}
	}
	if wantPort != port && (wantPort != "" || port != "80" && port != "443") {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		allowed, err := netip.ParseAddr(want)
		return err == nil && allowed == ip.Unmap()
	}
	if end, wild := strings.CutPrefix(want, "*"); wild {
		return strings.HasSuffix(host, end) && len(host) > len(end)
	}
	return host == want
}
