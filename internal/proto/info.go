package proto

import (
	"fmt"
	"strings"
)

// Info is the answer to info.
type Info struct {
	Name     string   `json:"name"`
	System   string   `json:"system"`
	Arch     string   `json:"arch"`
	Hop      string   `json:"hop"`
	Can      []string `json:"can"` // ops, and what a start can have
	Mode     string   `json:"mode"`
	Network  bool     `json:"network"`
	Folder   string   `json:"folder"`
	Hosts    []string `json:"hosts,omitempty"`
	Logins   []string `json:"logins,omitempty"`
	Read     []string `json:"read,omitempty"`
	Sandbox  string   `json:"sandbox,omitempty"` // why there is none
	Sessions int      `json:"sessions"`
	Limits   struct { // 0 is no limit
		Sessions  int   `json:"sessions"`
		Seconds   int   `json:"seconds"`
		Output    int64 `json:"output"`
		Memory    int64 `json:"memory"`
		Processes int   `json:"processes"`
	} `json:"limits"`
	Load  string   `json:"load"` // for people
	Cores int      `json:"cores,omitempty"`
	Busy  *float64 `json:"busy,omitempty"` // load of one minute for each core; missing when unknown

	Memory   int64  `json:"memory,omitempty"` // bytes; in a container, its share
	Free     int64  `json:"free,omitempty"`
	Overload string `json:"overload,omitempty"` // what is missing: memory or processor
}

// DescribeRights is how people see rights, on both computers.
func DescribeRights(mode string, network bool, hosts, logins, read []string) string {
	if mode == "full" { // the rest is only about the sandbox
		return "full: everything, without asking"
	}
	s := mode
	if n := DescribeNetwork(network, hosts); n != "off" {
		s += ", network: " + n
	}
	if len(logins) > 0 {
		s += ", logins: " + strings.Join(logins, " ")
	}
	if len(read) > 0 {
		s += ", can read " + strings.Join(read, " ")
	}
	return s
}

func DescribeNetwork(all bool, hosts []string) string {
	switch {
	case all:
		return "all"
	case len(hosts) > 0:
		return strings.Join(hosts, " ")
	}
	return "off"
}

func (i Info) String() string {
	g := DescribeRights(i.Mode, i.Network, i.Hosts, i.Logins, i.Read)
	s := fmt.Sprintf("name: %s\nsystem: %s/%s\nhop: %s\nmode: %s\nshared folder: %s\nsessions: %d", i.Name, i.System, i.Arch, i.Hop, g, i.Folder, i.Sessions)
	if i.Limits.Sessions > 0 {
		s += fmt.Sprintf(" of %d", i.Limits.Sessions)
	}
	if i.Sandbox != "" {
		s += "\nno sandbox: " + i.Sandbox
	}
	if i.Overload != "" {
		s += "\noverloaded: " + Overload{Why: i.Overload, Memory: i.Memory, Free: i.Free, Busy: busy(i)}.String()
	}
	return s + "\n\n" + i.Load
}

func busy(i Info) float64 {
	if i.Busy == nil {
		return 0
	}
	return *i.Busy
}
