// Conformance checks an implementation of the machine side of the hop protocol.
//
//	go run github.com/TheAlphaOnes/hop/spec/conformance@latest -- <command>
//
// The command opens one connection to the gate, with its standard input and output:
// the gate itself, or something like `ssh box my-gate`. It is started for each check,
// often more than once. The machine needs /bin/sh, awk and stty, and rights to run
// commands. The checks change nothing outside of the shared folder.
package main

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"time"
)

func main() {
	level := flag.String("level", "", "a level that the gate must have: core, sessions, news, files or terminal (default: those that its info names)")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: conformance [--level sessions] -- <command that starts a gate>")
		os.Exit(2)
	}
	g, err := newGate(flag.Args())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if !report(g, *level) {
		os.Exit(1)
	}
}

// report runs all that is for this gate, and says whether all of it passed.
func report(g *gate, must string) bool {
	var info struct{ Can []string }
	if err := g.one(object{"op": "info"}, &info); err != nil {
		fmt.Printf("FAIL  core      the gate does not answer to info\n      %v\n", err)
		return false
	}
	passed, failed, skipped := 0, 0, 0
	for _, c := range checks {
		missing := slices.DeleteFunc(slices.Clone(c.needs), func(s string) bool { return slices.Contains(info.Can, s) })
		if len(missing) > 0 && c.level != must {
			skipped++
			continue
		}
		start := time.Now()
		if err := c.run(g); err != nil {
			failed++
			fmt.Printf("FAIL  %-9s %s\n      %v\n", c.level, c.rule, err)
			continue
		}
		passed++
		fmt.Printf("ok    %-9s %s (%d ms)\n", c.level, c.rule, time.Since(start).Milliseconds())
	}
	fmt.Printf("\n%d passed, %d failed, %d not for this gate\n", passed, failed, skipped)
	return failed == 0
}
