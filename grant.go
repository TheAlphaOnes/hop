package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

func (g Grant) String() string {
	return describeRights(g.Mode, g.Network, g.Hosts, g.Logins, g.Read)
}

// describeRights is how people see rights, on both computers.
func describeRights(mode string, network bool, hosts, logins, read []string) string {
	s := mode
	if n := describeNetwork(network, hosts); n != "off" {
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

func describeNetwork(all bool, hosts []string) string {
	switch {
	case all:
		return "all"
	case len(hosts) > 0:
		return strings.Join(hosts, " ")
	}
	return "off"
}

func (i Info) String() string {
	g := describeRights(i.Mode, i.Network, i.Hosts, i.Logins, i.Read)
	s := fmt.Sprintf("name: %s\nsystem: %s/%s\nhop: %s\nmode: %s\nshared folder: %s\nsessions: %d of %d", i.Name, i.System, i.Arch, i.Hop, g, i.Folder, i.Sessions, i.Limits.Sessions)
	if i.Sandbox != "" {
		s += "\nno sandbox: " + i.Sandbox
	}
	return s + "\n\n" + i.Load
}

// changeGrant changes the rights of one computer, or those of all that have
// none of their own. In that case, limit can also take away from the others.
func changeGrant(peer string, fn func(*Grant) error, limit ...func(*Grant) error) (Grant, error) {
	var g Grant
	err := updateState(func(s *State) error {
		g = s.Grant
		if peer != "" {
			p, ok := s.Peers[peer]
			if !ok {
				return fmt.Errorf("there is no paired computer %q; see `hop peers`", peer)
			}
			g = s.grantOf(peer)
			g.Read, g.Hosts, g.Logins = slices.Clone(g.Read), slices.Clone(g.Hosts), slices.Clone(g.Logins)
			if err := fn(&g); err != nil {
				return err
			}
			own := g
			p.Grant = &own
			s.Peers[peer] = p
			return nil
		}
		if err := fn(&g); err != nil {
			return err
		}
		s.Grant = g
		for id, p := range s.Peers {
			for _, fn := range limit {
				if p.Grant == nil {
					continue
				}
				own := *p.Grant
				if err := fn(&own); err != nil {
					return err
				}
				p.Grant = &own
				s.Peers[id] = p
			}
		}
		return nil
	})
	return g, err
}

// tellOwn names the computers that a change for all did not reach.
func tellOwn(peer string) {
	s, err := loadState()
	if err != nil || peer != "" {
		return
	}
	for id, p := range s.Peers {
		if p.Grant != nil {
			fmt.Printf("%s (%s) has rights of its own: %s; change them with --for %s\n", p.Name, id, p.Grant, id)
		}
	}
}

// strength orders the modes.
func strength(mode string) int { return slices.Index([]string{ModeRead, ModeSandbox, ModeHost}, mode) }

// programFolders finds what a program needs in order to start: the folder of
// its link, and that of the program itself or of its npm package.
func programFolders(program string) ([]string, error) {
	link, err := exec.LookPath(program)
	if err != nil {
		return nil, fmt.Errorf("%s is not installed here", program)
	}
	if link, err = filepath.Abs(link); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(link)
	if err != nil {
		return nil, err
	}
	folders := []string{filepath.Dir(link)}
	if root, _, found := strings.Cut(real, "/lib/node_modules/"); found {
		folders = append(folders, root)
	} else if root, _, found := strings.Cut(real, "/versions/"); found {
		folders = append(folders, root+"/versions") // so that it still works after an update
	} else {
		folders = append(folders, filepath.Dir(real))
	}
	var needed []string
	for _, f := range folders {
		r, err := realPath(f)
		if err != nil {
			return nil, err
		}
		if err := checkShared(r, false); err != nil {
			return nil, err
		}
		there := slices.ContainsFunc([]string{"/usr", "/bin", "/sbin", "/opt"}, func(p string) bool { return inside(p, r) })
		if !there && !slices.Contains(needed, r) {
			needed = append(needed, r)
		}
	}
	return needed, nil
}

func grantCommands() []*cobra.Command {
	var network, stay bool
	var peer string
	var limits Limits
	mode := &cobra.Command{Use: "mode [read-only|sandbox|host]", Short: "Show or change what agents can do here", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			lower := false
			g, err := changeGrant(peer, func(g *Grant) error {
				if len(args) == 1 {
					switch args[0] {
					case ModeRead:
						lower = true
					case ModeSandbox, ModeHost:
						if err := proveSandbox(); err != nil {
							return err
						}
						lower = args[0] == ModeSandbox && g.Mode == ModeHost
					default:
						return fmt.Errorf("unknown mode %q", args[0])
					}
					g.Mode = args[0]
				}
				if cmd.Flags().Changed("network") {
					lower = lower || !network && (g.Network || len(g.Hosts) > 0)
					g.Network, g.Hosts = network, nil
				}
				for flag, set := range map[string]func(){"max-sessions": func() { g.Limits.Sessions = limits.Sessions },
					"max-hours": func() { g.Limits.Hours = limits.Hours }, "max-output-mb": func() { g.Limits.OutputMB = limits.OutputMB }} {
					if cmd.Flags().Changed(flag) {
						set()
					}
				}
				return nil
			}, func(g *Grant) error { // to take away means from everybody
				if len(args) == 1 && strength(args[0]) < strength(g.Mode) {
					g.Mode, lower = args[0], true
				}
				if cmd.Flags().Changed("network") && !network {
					lower = lower || g.Network || len(g.Hosts) > 0
					g.Network, g.Hosts = false, nil
				}
				return nil
			})
			if err != nil {
				return err
			}
			s, err := loadState()
			if err != nil {
				return err
			}
			fmt.Printf("mode: %s\nshared folder: %s\nlimits: %d sessions, %s and %d MB of output for each\n", g, s.Workspace,
				g.Limits.maxSessions(), g.Limits.maxTime(), g.Limits.maxOutput()>>20)
			tellOwn(peer)
			if !lower || stay {
				return nil
			}
			// Less rights must also count for what runs already.
			return stopAll(peer)
		}}
	mode.Flags().BoolVar(&network, "network", false, "let sandboxed commands use the whole network, also that of your home and of this machine (see `hop network` for less)")
	mode.Flags().StringVar(&peer, "for", "", "only for one computer, by its id from `hop peers`")
	mode.Flags().BoolVar(&stay, "keep-running", false, "don't stop what runs already when you take rights away")
	mode.Flags().IntVar(&limits.Sessions, "max-sessions", 0, "how many sessions a computer can have at once")
	mode.Flags().IntVar(&limits.Hours, "max-hours", 0, "how long a session can run")
	mode.Flags().IntVar(&limits.OutputMB, "max-output-mb", 0, "how much a session can write to its output")

	allow := &cobra.Command{Use: "allow <program>", Short: "Let the sandbox start a program from your home folder, such as claude", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			folders, err := programFolders(args[0])
			if err != nil {
				return err
			}
			if len(folders) == 0 {
				fmt.Printf("%s works in the sandbox already\n", args[0])
				return nil
			}
			_, err = changeGrant(peer, func(g *Grant) error {
				for _, f := range folders {
					if !slices.Contains(g.Read, f) {
						g.Read = append(g.Read, f)
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Printf("The sandbox can now read, and never change:\n  %s\n", strings.Join(folders, "\n  "))
			fmt.Println("Your logins are not shared. `hop login` gives claude and codex a key that they can't see; for others, use `hop exec --env`.")
			return nil
		}}
	allow.Flags().StringVar(&peer, "for", "", "only for one computer, by its id from `hop peers`")

	disallow := &cobra.Command{Use: "disallow <folder>", Short: "Take a folder of hop allow back", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			_, err := changeGrant(peer, func(g *Grant) error {
				n := len(g.Read)
				if g.Read = slices.DeleteFunc(g.Read, func(p string) bool { return p == args[0] }); len(g.Read) == n {
					return errors.New("the sandbox can't read this folder; see `hop mode`")
				}
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "It counts for new sessions. `hop kill` stops those that run.")
			return nil
		}}
	disallow.Flags().StringVar(&peer, "for", "", "only for one computer, by its id from `hop peers`")
	return []*cobra.Command{mode, allow, disallow}
}
