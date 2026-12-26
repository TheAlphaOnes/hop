package client

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// tailBuffer keeps the end of what ssh complains about.
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if extra := len(t.b) - 4<<10; extra > 0 {
		t.b = append([]byte(nil), t.b[extra:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(proto.Printable(strings.ToValidUTF8(string(t.b), "?")))
}

// sshConfigQuote also turns the slashes of Windows around, because ssh reads a
// backslash as the start of something else.
func sshConfigQuote(p string) string {
	return `"` + strings.ReplaceAll(filepath.ToSlash(p), "%", "%%") + `"`
}

func dial(ctx context.Context, t Target, req proto.Request) (*link, error) {
	if t.Via == keys.Direct {
		return dialDirect(ctx, t, req)
	}
	l := &link{target: t}
	l.cmd = exec.CommandContext(ctx, "ssh", "-T", "-a", "-x",
		"-i", t.key, "-p", strconv.Itoa(t.Port), "-l", t.User,
		"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "CertificateFile=none", "-o", "BatchMode=yes",
		"-o", "PreferredAuthentications=publickey", "-o", "GSSAPIAuthentication=no",
		"-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlias=hop-"+t.Name, "-o", "HostKeyAlgorithms=ssh-ed25519",
		"-o", "UserKnownHostsFile="+sshConfigQuote(t.hostFile), "-o", "GlobalKnownHostsFile="+os.DevNull, "-o", "UpdateHostKeys=no", "-o", "VerifyHostKeyDNS=no",
		"-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ClearAllForwardings=yes", "-o", "PermitLocalCommand=no",
		"-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3",
		// The gate starts whatever stands here. But ssh may also try the user's
		// own keys, and with those the machine would run this and not the gate.
		"--", t.Address, "exit 1")
	var err error
	if l.in, err = l.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := l.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	l.out = bufio.NewReaderSize(out, 64<<10)
	l.cmd.Stderr = &l.errors
	// Ctrl+C in a terminal goes to all programs of the group. It must reach the
	// command on the machine, and not end the connection to it.
	l.cmd.SysProcAttr = ownGroup()
	l.cmd.WaitDelay = time.Second
	if err := l.cmd.Start(); err != nil {
		return nil, proto.NewProblem(proto.Unavailable, "can't start ssh: %v", err)
	}
	req.V, req.Machine = proto.Version, ""
	(&proto.Lines{W: l.in}).Send(req) // a failure shows when reading
	return l, nil
}
