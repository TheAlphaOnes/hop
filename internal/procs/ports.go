//go:build linux || darwin

package procs

import (
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// onePerPort sorts by port, and keeps of each the widest address, with the
// program that any of them knows.
func onePerPort(all []proto.Port) []proto.Port {
	slices.SortStableFunc(all, func(a, b proto.Port) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(width(b.Address), width(a.Address)))
	})
	out := []proto.Port{}
	for _, p := range all {
		if n := len(out); n == 0 || out[n-1].Port != p.Port {
			out = append(out, p)
		} else if out[n-1].PID == 0 {
			out[n-1].Program, out[n-1].PID = p.Program, p.PID
		}
	}
	return out
}

func width(address string) int {
	a, _ := netip.ParseAddr(address)
	switch {
	case a.IsUnspecified():
		return 2
	case a.IsLoopback():
		return 0
	}
	return 1
}

// listener is a line of /proc/net/tcp that waits for connections.
type listener struct {
	port  proto.Port
	inode string
}

// parseProcNet reads /proc/net/tcp or tcp6. An address there is written word by
// word, each in the byte order of the machine.
func parseProcNet(table string, order binary.ByteOrder) []listener {
	var all []listener
	for line := range strings.Lines(table) {
		f := strings.Fields(line)
		if len(f) < 10 || f[3] != "0A" { // 0A: it listens
			continue
		}
		at, port, _ := strings.Cut(f[1], ":")
		n, err := strconv.ParseUint(port, 16, 16)
		b, bad := hex.DecodeString(at)
		if err != nil || bad != nil || len(b) != 4 && len(b) != 16 {
			continue
		}
		for i := 0; i < len(b); i += 4 {
			order.PutUint32(b[i:], binary.BigEndian.Uint32(b[i:]))
		}
		address, _ := netip.AddrFromSlice(b)
		all = append(all, listener{proto.Port{Port: int(n), Address: address.Unmap().String()}, f[9]})
	}
	return all
}

// parseLsof reads the output of lsof -F pctn: one field on each line, with its
// letter first. A p begins a process, and an f one of its files.
func parseLsof(out string) []proto.Port {
	var all []proto.Port
	var pid int
	var program, kind string
	for line := range strings.Lines(out) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		switch value := line[1:]; line[0] {
		case 'p':
			pid, _ = strconv.Atoi(value)
			program = ""
		case 'c':
			program = value
		case 't':
			kind = value
		case 'n':
			i := strings.LastIndexByte(value, ':')
			if i < 0 {
				continue
			}
			port, err := strconv.ParseUint(value[i+1:], 10, 16)
			if err != nil {
				continue
			}
			host := strings.Trim(value[:i], "[]")
			if host == "*" && kind == "IPv6" {
				host = "::"
			} else if host == "*" {
				host = "0.0.0.0"
			}
			if address, err := netip.ParseAddr(host); err == nil {
				all = append(all, proto.Port{Port: int(port), Address: address.Unmap().String(), Program: program, PID: pid})
			}
		}
	}
	return all
}
