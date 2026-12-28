package client

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// shareThere makes a code on a machine, for one that will be under this computer
// there. The port can be one that a router passes on, which the machine does not
// know; then it takes that of its own settings.
const shareThere = `way=$1 port=$2; shift 2
"$HOP_BIN" share --link --json "$way" --port "$port" "$@" 2>/dev/null || "$HOP_BIN" share --link --json "$way" "$@"`

// Between is a link: From can work on To.
type Between struct {
	From, To string // names of machines here
	Name     string // of To, on From; that of here by default
	Mode     string // of From, on To; by default that of new computers there
}

// Make connects the two machines without this computer in between. It gives the rights
// that From has.
func (b Between) Make(ctx context.Context) (mode string, err error) {
	if b.Name == "" {
		b.Name = b.To
	}
	from, to, err := b.find(ctx)
	if err != nil {
		return "", err
	}
	way := "--direct=" + strconv.FormatBool(to.Via == keys.Direct)
	args := []string{way, strconv.Itoa(to.Port)}
	if b.Mode != "" {
		args = append(args, "--mode="+b.Mode)
	}
	out, err := onMachine(ctx, to, shareThere, args...)
	if err != nil {
		return "", fmt.Errorf("could not share %s: %w", b.To, err)
	}
	code, mode, err := b.readCode(out, to)
	if err != nil {
		return "", fmt.Errorf("%s: %w", b.To, err)
	}
	// As input, because the log of the machine has the arguments.
	if _, err := onMachineWith(ctx, from, []byte(code.String()), `"$HOP_BIN" add --name "$1" "$(cat)"`, b.Name); err != nil {
		return "", fmt.Errorf("%s could not connect to %s: %w\nthey must reach each other; give %[2]s an address that works from there with `hop address %[2]s --add`", b.From, b.To, err)
	}
	return mode, nil
}

// readCode adds the addresses that work from here to those that the machine knows.
func (b Between) readCode(out string, to Target) (keys.Code, string, error) {
	text := codeRe.FindString(out)
	if text == "" {
		return keys.Code{}, "", errors.New("it gave no code")
	}
	code, err := keys.ParseCode(text)
	if err != nil {
		return code, "", err
	}
	own := Machine{Address: code.Address, Port: code.Port}
	m := Machine{}
	if err := m.setAddresses(append(append(to.Addresses(), own.Addresses()...), code.Also...)); err != nil {
		return code, "", err
	}
	code.Address, code.Port, code.Also = m.Address, m.Port, m.Also[:min(len(m.Also), keys.MaxAlso)]
	mode := ""
	for _, known := range []string{"read-only", "sandbox", "host", "full"} {
		if strings.Contains(out, `"mode": "`+known+`"`) {
			mode = known
		}
	}
	return code, mode, code.Validate()
}

// Remove takes the access of From away again.
func (b Between) Remove(ctx context.Context) error {
	if b.Name == "" {
		b.Name = b.To
	}
	from, err := FindMachine(b.From)
	if err != nil {
		return err
	}
	_, err = onMachine(ctx, from, `"$HOP_BIN" remove "$1"`, b.Name)
	return err
}

// find also checks the rights, because a link needs all of them on both sides: one
// can give no more than what one has, and a sandbox can't keep a key.
func (b Between) find(ctx context.Context) (from, to Target, err error) {
	if b.From == b.To {
		return from, to, errors.New("a link is between two machines")
	}
	if !keys.NameRe.MatchString(b.Name) {
		return from, to, fmt.Errorf("bad name %q", b.Name)
	}
	if from, err = FindMachine(b.From); err != nil {
		return from, to, err
	}
	if to, err = FindMachine(b.To); err != nil {
		return from, to, err
	}
	for _, t := range []Target{from, to} {
		var i proto.Info
		if err := AskMachine(ctx, t.Name, proto.Request{Op: "info", Quick: true}, &i); err != nil {
			return from, to, fmt.Errorf("%s: %w", t.Name, err)
		}
		if i.Mode != "full" {
			return from, to, fmt.Errorf("this computer has no full rights on %s, so its owner has to link the two: run `hop share --mode sandbox` on %s, and `hop add` with its code on %s", t.Name, b.To, b.From)
		}
		if !slices.Contains(i.Can, "machines") {
			return from, to, fmt.Errorf("hop on %s is too old for links; update it with `hop update %[1]s`", t.Name)
		}
	}
	return from, to, nil
}
