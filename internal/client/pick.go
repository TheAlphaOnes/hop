package client

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// askTime is how long Pick waits for each machine.
const askTime = 5 * time.Second

// IsSelector says whether a command has to choose a machine. No name of a
// machine has an @.
func IsSelector(name string) bool { return strings.HasPrefix(name, "@") }

// selector is what a machine must be. An empty field fits all.
type selector struct{ system, arch string }

func parseSelector(text string) (selector, error) {
	system, arch, both := strings.Cut(strings.TrimPrefix(text, "@"), "/")
	isSystem := slices.Contains([]string{"linux", "darwin", "android"}, system)
	isArch := func(s string) bool {
		return slices.Contains([]string{"amd64", "arm64", "arm", "386", "riscv64", "ppc64le", "s390x", "loong64", "mips64le"}, s)
	}
	switch {
	case system == "any" && !both:
		return selector{}, nil
	case isSystem && (!both || isArch(arch)):
		return selector{system, arch}, nil
	case isArch(system) && !both:
		return selector{arch: system}, nil
	}
	return selector{}, proto.NewProblem(proto.BadRequest, "%q chooses no machine; use @any, @linux, @darwin, @arm64 or @linux/arm64", text)
}

// candidate is a machine with what it said, or why it said nothing.
type candidate struct {
	name string
	info proto.Info
	err  error
}

// Pick gives the machine for a selector: of those that fit and can run
// something, the least busy one.
func Pick(ctx context.Context, text string) (string, error) {
	want, err := parseSelector(text)
	if err != nil {
		return "", err
	}
	list, err := MachineList()
	if err != nil {
		return "", err
	}
	all := make([]candidate, len(list))
	done := make(chan struct{})
	for i, m := range list {
		go func() {
			all[i] = ask(ctx, m.Name)
			done <- struct{}{}
		}()
	}
	for range list {
		<-done
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return choose(text, want, all)
}

// ask never takes longer than askTime, also when a connection does not give up.
func ask(ctx context.Context, name string) candidate {
	ctx, cancel := context.WithTimeout(ctx, askTime)
	defer cancel()
	answer := make(chan candidate, 1)
	go func() {
		c := candidate{name: name}
		c.err = AskMachine(ctx, name, proto.Request{Op: "info", Quick: true}, &c.info)
		answer <- c
	}()
	select {
	case c := <-answer:
		return c
	case <-ctx.Done():
		return candidate{name: name, err: ctx.Err()}
	}
}

// unfit says why a machine can't be chosen, or nothing.
func (s selector) unfit(c candidate) string {
	if c.err != nil {
		switch p := proto.AsProblem(c.err); p.Code {
		case proto.NoAccess, proto.WrongHost:
			return p.Code
		}
		return "offline"
	}
	switch {
	case s.system != "" && s.system != c.info.System || s.arch != "" && s.arch != c.info.Arch:
		return proto.Printable(c.info.System + "/" + c.info.Arch)
	case c.info.Mode == "read-only":
		return "read-only"
	}
	return ""
}

// busy counts a machine that does not know it as full.
func busy(i proto.Info) float64 {
	if i.Busy == nil {
		return 1
	}
	return *i.Busy
}

func choose(text string, want selector, all []candidate) (string, error) {
	var fit []candidate
	var why []string
	for _, c := range all {
		if reason := want.unfit(c); reason != "" {
			why = append(why, c.name+" is "+reason)
		} else {
			fit = append(fit, c)
		}
	}
	if len(fit) == 0 {
		if len(all) == 0 {
			return "", proto.NewProblem(proto.NotFound, "no machine fits %s: there are none yet; see `hop add`", text)
		}
		return "", proto.NewProblem(proto.NotFound, "no machine fits %s: %s", text, strings.Join(why, ", "))
	}
	return slices.MinFunc(fit, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(overloaded(a.info), overloaded(b.info)), cmp.Compare(busy(a.info), busy(b.info)), cmp.Compare(a.info.Sessions, b.info.Sessions), cmp.Compare(a.name, b.name))
	}).name, nil
}

// overloaded is 1 for a machine that others should come before.
func overloaded(i proto.Info) int {
	if i.Overload != "" {
		return 1
	}
	return 0
}
