//go:build linux || darwin

package procs

import (
	"encoding/binary"
	"slices"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func TestParseProcNet(t *testing.T) {
	const table = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1111 1 0000000000000000 100 0 0 10 0
   1: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 2222 1 0000000000000000 100 0 0 10 0
   2: 0100007F:C000 0100007F:0BB8 01 00000000:00000000 00:00000000 00000000  1000        0 3333 1 0000000000000000 100 0 0 10 0
   3: 00000000000000000000000001000000:1538 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 999 0 4444 1 0 100 0 0 10 0
   4: 0000000000000000FFFF00000100007F:1F90 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 999 0 5555 1 0 100 0 0 10 0
   5: 00000000000000000000000000000000:0050 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 6666 1 0 100 0 0 10 0
`
	want := []listener{
		{proto.Port{Port: 3000, Address: "127.0.0.1"}, "1111"},
		{proto.Port{Port: 22, Address: "0.0.0.0"}, "2222"},
		{proto.Port{Port: 5432, Address: "::1"}, "4444"},
		{proto.Port{Port: 8080, Address: "127.0.0.1"}, "5555"},
		{proto.Port{Port: 80, Address: "::"}, "6666"},
	}
	if got := parseProcNet(table, binary.LittleEndian); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	big := "0: 7F000001:0050 00000000:0000 0A 0:0 00:0 0 0 0 7 1\n"
	if got := parseProcNet(big, binary.BigEndian); len(got) != 1 || got[0].port.Address != "127.0.0.1" {
		t.Errorf("%+v", got)
	}
}

func TestParseLsof(t *testing.T) {
	const out = "p10\ncnode\nf3\ntIPv4\nn127.0.0.1:3000\nf4\ntIPv6\nn[::1]:3000\n" +
		"p11\nca (very) odd: name\nf5\ntIPv6\nn*:8080\nf6\ntIPv4\nn*:7000\nf7\ntIPv6\nn[::ffff:127.0.0.1]:9000\nf8\nnnonsense\n"
	want := []proto.Port{
		{Port: 3000, Address: "127.0.0.1", Program: "node", PID: 10},
		{Port: 3000, Address: "::1", Program: "node", PID: 10},
		{Port: 8080, Address: "::", Program: "a (very) odd: name", PID: 11},
		{Port: 7000, Address: "0.0.0.0", Program: "a (very) odd: name", PID: 11},
		{Port: 9000, Address: "127.0.0.1", Program: "a (very) odd: name", PID: 11},
	}
	if got := parseLsof(out); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestOnePerPort(t *testing.T) {
	got := onePerPort([]proto.Port{
		{Port: 90, Address: "127.0.0.1", Program: "a", PID: 1},
		{Port: 80, Address: "127.0.0.1"},
		{Port: 90, Address: "0.0.0.0"},
		{Port: 80, Address: "192.168.1.5"},
	})
	want := []proto.Port{{Port: 80, Address: "192.168.1.5"}, {Port: 90, Address: "0.0.0.0", Program: "a", PID: 1}}
	if !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}
