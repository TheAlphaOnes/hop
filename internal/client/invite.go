package client

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/keys"
)

// InstallScript gets the newest hop, and checks its checksum.
const InstallScript = "https://raw.githubusercontent.com/TheAlphaOnes/hop/master/install.sh"

// Install is for the shell of a machine that may have nothing.
const Install = `install_hop() {
  script=$(if command -v curl >/dev/null; then curl -fsSL "$1"; elif command -v wget >/dev/null; then wget -qO- "$1"; else echo "hop: this machine needs curl or wget" >&2; exit 1; fi) || return 1
  [ -n "$script" ] || return 1
  printf '%s\n' "$script" | sh
}
`

// inviteScript shares the machine with whoever runs it there. What it has to say
// goes to the errors, and only the code to the output.
const inviteScript = Install + `
PATH="$HOME/.local/bin:/usr/local/bin:$PATH"
if ! command -v hop >/dev/null; then
  echo "Installing hop there ..." >&2
  install_hop ` + InstallScript + ` >&2 || exit 1
fi
way=$1
shift
if [ "$way" = ssh ]; then
  port=${SSH_CONNECTION##* }
  exec hop share --direct=false --port "${port:-22}" "$@"
fi
exec hop share --direct "$@"
`

var (
	codeRe = regexp.MustCompile(`hop_[A-Za-z0-9_-]{40,}`)
	// destinationRe is what one can give to ssh: a name of its settings, or user@address.
	destinationRe = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9._-]*@)?[A-Za-z0-9][A-Za-z0-9.:-]*$`)
)

// IsDestination says whether a text can be the login of a server, and not a code.
func IsDestination(s string) bool {
	return destinationRe.MatchString(s) && !strings.HasPrefix(s, "hop_")
}

// sshSettings asks ssh which user, host and port it would take, with the settings of the user.
func sshSettings(ctx context.Context, destination string, port int) (user, host string, _ int, err error) {
	args := []string{"-G"}
	if port != 0 {
		args = append(args, "-p", strconv.Itoa(port))
	}
	out, err := exec.CommandContext(ctx, "ssh", append(args, "--", destination)...).Output()
	if err != nil {
		return "", "", 0, fmt.Errorf("ssh can't use %q: %w", destination, err)
	}
	for line := range strings.Lines(string(out)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "user":
			user = value
		case "hostname":
			host = value
		case "port":
			port, err = strconv.Atoi(value)
		}
	}
	return user, host, port, err
}

type InviteOptions struct {
	Name, Mode string // empty: what the machine takes by itself
	Port       int    // of SSH; 0 for that of the user's settings
	Ask        bool   // somebody can type a password
	SSH        bool   // stay on SSH after the pairing
}

// Invite logs in to a server with the SSH of the user, installs hop there if it is
// missing, and brings back a code. Only this once it uses the keys of the user. Without
// o.SSH, the code is for hop itself, which then needs no SSH any more.
func Invite(ctx context.Context, destination string, o InviteOptions) (keys.Code, error) {
	var code keys.Code
	_, address, found := strings.Cut(destination, "@")
	if !found {
		address = destination
	}
	switch {
	case !IsDestination(destination) || !keys.AddrRe.MatchString(address):
		return code, fmt.Errorf("%q is no login such as root@192.168.1.5", destination)
	case o.Name != "" && !keys.NameRe.MatchString(o.Name):
		return code, fmt.Errorf("bad name %q", o.Name)
	case strings.Trim(o.Mode, "abcdefghijklmnopqrstuvwxyz-") != "":
		return code, fmt.Errorf("there is no mode %q", o.Mode)
	}
	user, host, port, err := sshSettings(ctx, destination, o.Port)
	if err != nil {
		return code, err
	}
	// The remote shell puts the words together again, and all of them were checked.
	way := "ssh"
	if !o.SSH { // a name of ~/.ssh/config means something only to ssh
		if way, address = "direct", host; !keys.AddrRe.MatchString(address) {
			return code, fmt.Errorf("ssh knows no address for %q that works without it; use --ssh", destination)
		}
	}
	remote := "sh -s -- " + way + " --address " + address
	if o.Mode != "" {
		remote += " --mode " + o.Mode
	}
	if o.Name != "" {
		remote += " --name " + o.Name
	}
	args := []string{"-T", "-p", strconv.Itoa(port)}
	if !o.Ask {
		args = append(args, "-o", "BatchMode=yes")
	}
	cmd := exec.CommandContext(ctx, "ssh", append(args, "--", destination, remote)...)
	var complaints tailBuffer
	cmd.Stdin, cmd.Stderr = strings.NewReader(inviteScript), &complaints
	if o.Ask { // what it asks goes to the terminal itself; this is what it tells
		cmd.Stderr = io.MultiWriter(os.Stderr, &complaints)
	}
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return code, ctx.Err()
		}
		why := complaints.String()
		if o.Ask || why == "" {
			why = err.Error()
		}
		return code, fmt.Errorf("could not share %s: %s", destination, why)
	}
	text := ""
	for s := bufio.NewScanner(bytes.NewReader(out)); s.Scan(); { // a code is on one line
		if found := codeRe.FindString(s.Text()); found != "" {
			text = found
		}
	}
	if text == "" {
		return code, errors.New("the machine gave no code")
	}
	if code, err = keys.ParseCode(text); err != nil {
		return code, err
	}
	// The way that just worked, and not how the machine sees itself: it can be
	// behind a router, or have its address only in the settings of ssh here.
	code.Address, code.User = address, user
	if o.SSH {
		code.Port = port
	}
	// The machine was told this address, so its code names no other. Should one
	// name more, they come after it: only the machine with the key is used there.
	return code, code.Validate()
}
