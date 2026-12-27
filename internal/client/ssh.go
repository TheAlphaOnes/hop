package client

import (
	"bufio"
	"context"
	"io"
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

// sshWait is how many seconds ssh has to connect.
const sshWait = 10

func dial(ctx context.Context, t Target, req proto.Request) (*link, error) {
	switch {
	case t.Via == keys.Direct:
		return dialDirect(ctx, t, req)
	case len(t.Also) > 0:
		return dialAnySSH(ctx, t, req)
	}
	return dialSSH(ctx, t, req, sshWait)
}

// dialSSH starts ssh to the first address of the target.
func dialSSH(ctx context.Context, t Target, req proto.Request, wait int) (*link, error) {
	l := &link{target: t}
	share, used := shared(t)
	args := append([]string{"-T", "-a", "-x",
		"-i", t.key, "-p", strconv.Itoa(t.Port), "-l", t.User,
		"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "CertificateFile=none", "-o", "BatchMode=yes",
		"-o", "PreferredAuthentications=publickey", "-o", "GSSAPIAuthentication=no",
		"-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlias=hop-" + t.Name, "-o", "HostKeyAlgorithms=ssh-ed25519",
		"-o", "UserKnownHostsFile=" + sshConfigQuote(t.hostFile), "-o", "GlobalKnownHostsFile=" + os.DevNull, "-o", "UpdateHostKeys=no", "-o", "VerifyHostKeyDNS=no",
		"-o", "ClearAllForwardings=yes", "-o", "PermitLocalCommand=no",
		"-o", "ConnectTimeout=" + strconv.Itoa(wait), "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=3"}, share...)
	// The gate starts whatever stands here. But ssh may also try the user's
	// own keys, and with those the machine would run this and not the gate.
	args = append(args, "--", t.Address, "exit 1")
	l.cmd = exec.CommandContext(ctx, "ssh", args...)
	var err error
	if l.in, err = l.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := l.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	l.out = bufio.NewReaderSize(out, 64<<10)
	// Not a buffer, for which Wait would stay as long as anybody can write to it:
	// a shared connection keeps this open for its whole life, with older ssh.
	complaints, end, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	l.cmd.Stderr, l.complained = end, make(chan struct{})
	go func() {
		defer close(l.complained)
		defer complaints.Close()
		io.Copy(&l.errors, complaints)
	}()
	// Ctrl+C in a terminal goes to all programs of the group. It must reach the
	// command on the machine, and not end the connection to it.
	l.cmd.SysProcAttr = ownGroup()
	l.cmd.WaitDelay = time.Second
	err = l.cmd.Start()
	end.Close()
	if err != nil {
		return nil, proto.NewProblem(proto.Unavailable, "can't start ssh: %v", err)
	}
	req.V, req.Machine = proto.Version, ""
	l.used = used
	(&proto.Lines{W: l.in}).Send(req) // a failure shows when reading
	return l, nil
}
