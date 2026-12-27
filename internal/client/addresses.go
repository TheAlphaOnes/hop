package client

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// Addresses are all addresses of the machine as host:port, the preferred first.
func (m Machine) Addresses() []string {
	return append([]string{net.JoinHostPort(m.Address, strconv.Itoa(m.Port))}, m.Also...)
}

// setAddresses takes a list as Addresses gives it, and keeps each one once.
func (m *Machine) setAddresses(all []string) error {
	var once []string
	for _, a := range all {
		if !slices.Contains(once, a) {
			once = append(once, a)
		}
	}
	host, port, err := keys.SplitAddress(once[0])
	if err != nil {
		return err
	}
	m.Address, m.Port, m.Also = host, port, once[1:]
	if len(m.Also) == 0 {
		m.Also = nil
	}
	return nil
}

// at is the same machine with only this one address.
func (t Target) at(address string) Target {
	t.Machine.setAddresses([]string{address}) // it was checked when it got in the list
	return t
}

// ParseAddress reads what a user types: a host, or host:port. The port is 0 when
// none was said.
func ParseAddress(text string) (host string, port int, err error) {
	host = text
	if h, p, err := net.SplitHostPort(text); err == nil {
		if port, err = strconv.Atoi(p); err != nil || port < 1 || port > 65535 {
			return "", 0, fmt.Errorf("bad port %q", p)
		}
		host = h
	} else if inner, ok := strings.CutPrefix(text, "["); ok {
		host = strings.TrimSuffix(inner, "]")
	}
	if !keys.AddrRe.MatchString(host) {
		return "", 0, fmt.Errorf("bad address %q", host)
	}
	return host, port, nil
}

// changeAddresses changes the list of a machine, and forgets which one worked.
func changeAddresses(name string, fn func(m Machine) ([]string, error)) error {
	return UpdateMachines(func(all map[string]Machine) error {
		m, ok := all[name]
		if !ok {
			return proto.NewProblem(proto.NotFound, "there is no machine %q; see `hop list`", name)
		}
		list, err := fn(m)
		if err != nil {
			return err
		}
		if err := m.setAddresses(list); err != nil {
			return err
		}
		all[name] = m
		forgetRoute(name)
		return nil
	})
}

// ReplaceAddresses leaves the machine with one address. Without a port, it keeps
// that of the first one.
func ReplaceAddresses(name, host string, port int) error {
	return changeAddresses(name, func(m Machine) ([]string, error) {
		if port == 0 {
			port = m.Port
		}
		return []string{net.JoinHostPort(host, strconv.Itoa(port))}, nil
	})
}

// AddAddress puts one more at the end, or with first at the front, where it also
// moves one that is there already.
func AddAddress(name, host string, port int, first bool) error {
	return changeAddresses(name, func(m Machine) ([]string, error) {
		if port == 0 {
			port = m.Port
		}
		added := net.JoinHostPort(host, strconv.Itoa(port))
		switch all := m.Addresses(); {
		case first:
			return append([]string{added}, all...), nil
		case slices.Contains(all, added):
			return nil, fmt.Errorf("%s has %s already", name, added)
		default:
			return append(all, added), nil
		}
	})
}

// RemoveAddress takes one out. Without a port, the host must be there only once.
func RemoveAddress(name, host string, port int) error {
	return changeAddresses(name, func(m Machine) ([]string, error) {
		all := m.Addresses()
		var found []string
		for _, a := range all {
			if h, p, err := keys.SplitAddress(a); err == nil && h == host && (port == 0 || p == port) {
				found = append(found, a)
			}
		}
		switch {
		case len(found) == 0:
			return nil, fmt.Errorf("%s has no address %s; see `hop address %s`", name, host, name)
		case len(found) > 1:
			return nil, fmt.Errorf("say which one: %s", strings.Join(found, " or "))
		case len(all) == 1:
			return nil, fmt.Errorf("that is the only address of %s; give a new one with `hop address %s <address>`", name, name)
		}
		return slices.DeleteFunc(all, func(a string) bool { return a == found[0] }), nil
	})
}
