//go:build linux || darwin

package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/machine"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/session"
)

// guidedShare asks what hop can't know, makes a code, and stays until the other
// computer is connected.
func guidedShare(ctx context.Context, l *lines) error {
	o := machine.ShareOptions{}
	if err := o.Fill(false); err != nil {
		return err
	}
	modes := []string{machine.ModeFull, machine.ModeSandbox, machine.ModeRead}
	inSandbox, usual := "Work in a sandbox that can change only one folder", 1
	switch {
	case sandbox.InContainer():
		usual = 0
	case sandbox.Ready() != nil:
		inSandbox, usual = "Work in a sandbox (there is none here yet; choose this to see why)", 2
	}
	n, err := l.choose("What may agents do on this machine?", usual,
		"Everything, without asking. For a server or container that is theirs", inSandbox, "Only look")
	if err != nil {
		return err
	}
	mode := modes[n]

	usual = 0
	if !o.Direct {
		if set, err := machine.LoadSettings(); err == nil && set["connect"] == "ssh" {
			usual = 1
		}
	}
	n, err = l.choose("How should the other computer get in?", usual,
		"Directly, over Tailscale or your network. Needs only hop, and a network that lets UDP through",
		"Through the SSH server of this machine. For where UDP does not get through, or the open internet")
	if err != nil {
		return err
	}
	o = machine.ShareOptions{Mode: mode, Direct: n == 0}
	if err := o.Fill(true); err != nil {
		return err
	}
	fmt.Println()
	for {
		name, err := l.ask(fmt.Sprintf("Name of this machine [%s]: ", o.Name))
		if err != nil {
			return err
		}
		if name = cmp.Or(name, o.Name); keys.NameRe.MatchString(name) {
			o.Name = name
			break
		}
		fmt.Println("Use letters, digits, dots and dashes, such as build-server.")
	}
	found := cmp.Or(o.Address, strings.Join(machine.OwnAddresses(), ","))
	if sandbox.InContainer() {
		fmt.Println("This is a container, so give the address of its host, which must pass the port on.")
	}
	for o.Address = ""; o.Address == ""; {
		address, err := l.ask(fmt.Sprintf("Address that the other computer can reach [%s]: ", found))
		if err != nil {
			return err
		}
		if address = cmp.Or(address, found); machine.GoodAddresses(address) {
			o.Address = address
			break
		}
		fmt.Println("Give an IP address, a domain or a Tailscale name.")
	}
	fmt.Println()
	code, err := share(o, false)
	if err != nil {
		return err
	}
	fmt.Println("Waiting for the other computer ... (ctrl+c to leave; the code stays good)")
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	name, err := machine.WaitForPairing(ctx, code.ID)
	switch {
	case errors.Is(err, context.Canceled):
		fmt.Println()
		return nil
	case err != nil:
		return err
	case name == "":
		fmt.Println("Nobody used the code in time. Share again for a new one.")
	default:
		fmt.Printf("%s is connected. You are done here.\n", proto.Printable(name))
	}
	return nil
}

type access struct {
	id string
	machine.Peer
}

// peersHere gives who has access, oldest first.
func peersHere() (*machine.State, []access, error) {
	s, err := machine.LoadState()
	if err != nil {
		return nil, nil, err
	}
	var all []access
	for id, p := range s.Peers {
		all = append(all, access{id, p})
	}
	slices.SortFunc(all, func(a, b access) int { return a.Added.Compare(b.Added) })
	return s, all, nil
}

// accessHere is one line about this computer as a machine to control. It is empty
// when nobody has access.
func accessHere() string {
	s, peers, err := peersHere()
	if err != nil || len(peers) == 0 {
		return ""
	}
	running := 0
	all, _ := session.All("")
	for _, r := range all {
		if r.Lives() {
			running++
		}
	}
	text := fmt.Sprintf("who works on this one: %d with access, %d running", len(peers), running)
	if n := waiting(s); n > 0 {
		text += fmt.Sprintf(", %d waiting for your yes", n)
	}
	return text
}

func waiting(s *machine.State) int { return len(questions(s)) }

// manageHere is for the owner of a machine that others control.
func manageHere(ctx context.Context, l *lines) error {
	for ctx.Err() == nil {
		s, peers, err := peersHere()
		if err != nil {
			return err
		}
		fmt.Print("\nWho has access:\n\n")
		for i, p := range peers {
			fmt.Printf("  %d  %s, since %s\n     %s%s\n", i+1, proto.Printable(p.Name), p.Added.Local().Format("2006-01-02"), s.GrantOf(p.id), through(s, p.Peer))
		}
		if len(peers) == 0 {
			fmt.Println("  nobody")
		}
		fmt.Print("\nWhat runs:\n\n")
		hop("running")
		if waiting(s) > 0 {
			fmt.Print("\nWaiting for your yes; type approve or deny, and the id:\n\n")
			hop("approve")
		}
		fmt.Print("\nA number changes that computer. log: what agents did. kill: stop all that runs. back.\n\n")
		answer, err := l.ask("> ")
		if err != nil {
			return err
		}
		var id string
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(peers) {
			if err := changePeer(l, peers[n-1]); err != nil {
				return err
			}
			continue
		}
		switch _, scanErr := fmt.Sscanf(answer, "approve %s", &id); {
		case scanErr == nil:
			hop("approve", id)
		case strings.HasPrefix(answer, "deny "):
			hop("approve", "--deny", strings.TrimSpace(answer[5:]))
		case answer == "log":
			hop("log", "-n", "30")
		case answer == "kill":
			hop(answer)
		case answer == "", answer == "back", answer == "quit":
			return nil
		default:
			fmt.Println("There is no such choice.")
		}
	}
	return nil
}

func changePeer(l *lines, p access) error {
	n, err := l.choose("What may "+proto.Printable(p.Name)+" do here?", 5,
		"Everything, without asking",
		"Work in a sandbox",
		"Work in a sandbox, and ask you for single commands outside of it",
		"Only look",
		"Nothing. Take its access away, and stop what it runs",
		"Leave it as it is")
	if err != nil {
		return err
	}
	switch modes := []string{machine.ModeFull, machine.ModeSandbox, machine.ModeHost, machine.ModeRead}; {
	case n < len(modes):
		hop("mode", modes[n], "--for", p.id)
	case n == len(modes):
		hop("revoke", p.id)
	}
	return nil
}
