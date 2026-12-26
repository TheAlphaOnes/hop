package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func keyPath(name string) string       { return filepath.Join(hopHome, "keys", name) }
func knownHostPath(name string) string { return filepath.Join(hopHome, "keys", name+".host") }

// target is a machine together with the keys for it.
type target struct {
	name, key, hostFile string
	Machine
}

func findMachine(name string) (target, error) {
	machines, err := loadMachines()
	if err != nil {
		return target{}, err
	}
	m, ok := machines[name]
	if !ok {
		return target{}, problem(notFound, "there is no machine %q; see `hop list`", name)
	}
	return target{name, keyPath(name), knownHostPath(name), m}, nil
}

// link is one connection to a gate.
type link struct {
	target target
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	errors tailBuffer
	met    bool

	// Only for a direct connection:
	wire   *wire
	done   func()
	failed *Problem
}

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
	return strings.TrimSpace(printable(strings.ToValidUTF8(string(t.b), "?")))
}

func sshConfigQuote(p string) string { return `"` + strings.ReplaceAll(p, "%", "%%") + `"` }

func dial(ctx context.Context, t target, req Request) (*link, error) {
	if t.Via == viaDirect {
		return dialDirect(ctx, t, req)
	}
	l := &link{target: t}
	l.cmd = exec.CommandContext(ctx, "ssh", "-T", "-a", "-x",
		"-i", t.key, "-p", strconv.Itoa(t.Port), "-l", t.User,
		"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "CertificateFile=none", "-o", "BatchMode=yes",
		"-o", "PreferredAuthentications=publickey", "-o", "GSSAPIAuthentication=no",
		"-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlias=hop-"+t.name, "-o", "HostKeyAlgorithms=ssh-ed25519",
		"-o", "UserKnownHostsFile="+sshConfigQuote(t.hostFile), "-o", "GlobalKnownHostsFile=/dev/null", "-o", "UpdateHostKeys=no", "-o", "VerifyHostKeyDNS=no",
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
	l.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	l.cmd.WaitDelay = time.Second
	if err := l.cmd.Start(); err != nil {
		return nil, problem(unavailable, "can't start ssh: %v", err)
	}
	req.V, req.Machine = protocolVersion, ""
	(&lines{w: l.in}).send(req) // a failure shows when reading
	return l, nil
}

func (l *link) read() (Frame, error) {
	var f Frame
	// sshd starts the gate with the shell of the user, whose own settings may
	// print something first.
	for n := 0; !l.met && n < 200; n++ {
		if b, err := l.out.Peek(1); err != nil || b[0] == '{' {
			break
		}
		if _, err := readLine(l.out); err != nil {
			return f, err
		}
	}
	l.met = true
	err := readJSON(l.out, &f)
	if f.Error != nil {
		f.Error.Message = printable(f.Error.Message)
	}
	return f, err
}

// close ends the connection and says why there was none.
func (l *link) close() *Problem {
	if l.failed != nil {
		return l.failed
	}
	if l.wire != nil {
		l.in.Close()
		timer := time.AfterFunc(2*time.Second, func() { l.wire.Close() })
		defer timer.Stop()
		io.Copy(io.Discard, l.out)
		l.done()
		return problem(unreachable, "can't talk to %s: the connection was closed", l.target.name)
	}
	l.in.Close()
	timer := time.AfterFunc(2*time.Second, func() { l.cmd.Process.Kill() })
	defer timer.Stop()
	io.Copy(io.Discard, l.out)
	l.cmd.Wait()
	why, name := l.errors.String(), l.target.name
	switch {
	case strings.Contains(why, "Host key verification failed") || strings.Contains(why, "REMOTE HOST IDENTIFICATION"):
		return problem(wrongHost, "can't talk to %s: it has another key than when you paired it. If the machine was not set up again, somebody may be in between", name)
	case strings.Contains(why, "Permission denied"):
		return problem(noAccess, "can't talk to %s: it doesn't accept this computer any more", name)
	case l.cmd.ProcessState != nil && l.cmd.ProcessState.ExitCode() == 1:
		return problem(noAccess, "can't talk to %s: it did not answer like hop. Its access may be gone, or hop was moved there", name)
	case why == "":
		why = "the connection was closed"
	}
	return problem(unreachable, "can't talk to %s: %s", name, why)
}

// ask sends a request with one answer. Output before it goes to each.
func ask(ctx context.Context, t target, req Request, each func(Frame) error) (json.RawMessage, error) {
	l, err := dial(ctx, t, req)
	if err != nil {
		return nil, err
	}
	for {
		f, err := l.read()
		if err != nil {
			why := l.close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, why
		}
		if !f.last() {
			if each != nil {
				if err := each(f); err != nil {
					l.close()
					return nil, err
				}
			}
			continue
		}
		l.close()
		if f.Error != nil {
			return nil, f.Error
		}
		return f.OK, nil
	}
}

func askMachine(ctx context.Context, name string, req Request, answer any) error {
	t, err := findMachine(name)
	if err != nil {
		return err
	}
	b, err := ask(ctx, t, req, nil)
	if err != nil || answer == nil {
		return err
	}
	return json.Unmarshal(b, answer)
}

func addMachine(ctx context.Context, text, name string) (string, error) {
	code, err := parseCode(text)
	if err != nil {
		return "", err
	}
	if name == "" {
		name = code.Name
	}
	if !nameRe.MatchString(name) {
		return "", fmt.Errorf("bad machine name %q", name)
	}
	machines, err := loadMachines()
	if err != nil {
		return "", err
	}
	if _, ok := machines[name]; ok {
		return "", fmt.Errorf("you already have a machine called %s; use --name for another name", name)
	}
	if err := os.MkdirAll(filepath.Join(hopHome, "keys"), 0o700); err != nil {
		return "", err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	pub, err := publicLine(key)
	if err != nil {
		return "", err
	}
	ok := false
	once := keyPath(name) + ".once"
	defer func() {
		os.Remove(once)
		if !ok {
			os.Remove(keyPath(name))
			os.Remove(knownHostPath(name))
		}
	}()
	if err := writePrivateKey(once, ed25519.NewKeyFromSeed(code.Seed)); err != nil {
		return "", err
	}
	if err := writePrivateKey(keyPath(name), key); err != nil {
		return "", err
	}
	hostLine := "hop-" + name + " ssh-ed25519 " + code.HostKey + "\n"
	if err := writeAtomic(knownHostPath(name), []byte(hostLine), 0o600); err != nil {
		return "", err
	}
	client, _ := os.Hostname()
	client, _, _ = strings.Cut(client, ".")
	m := Machine{Address: code.Address, Port: code.Port, User: code.User, Via: code.Via}
	if _, err := ask(ctx, target{name, once, knownHostPath(name), m}, Request{Op: "pair", Key: pub, Client: client}, nil); err != nil {
		if p := asProblem(err); p.Code == noAccess {
			return "", problem(noAccess, "%s. A code works once and for a short time; if it has expired or was used, run `hop share` again", p.Message)
		}
		return "", err
	}
	// The code is used up now, so keep the key even if the next step fails.
	ok = true
	if err := updateMachines(func(all map[string]Machine) error { all[name] = m; return nil }); err != nil {
		return "", err
	}
	if err := askMachine(ctx, name, Request{Op: "info"}, nil); err != nil {
		return "", fmt.Errorf("paired, but the first check failed: %w", err)
	}
	return name, nil
}

func forgetMachine(name string) error {
	return updateMachines(func(all map[string]Machine) error {
		if _, ok := all[name]; !ok {
			return fmt.Errorf("there is no machine %q", name)
		}
		delete(all, name)
		os.Remove(keyPath(name))
		os.Remove(knownHostPath(name))
		return nil
	})
}
