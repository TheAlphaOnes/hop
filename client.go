package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func keyPath(name string) string       { return filepath.Join(hopHome, "keys", name) }
func knownHostPath(name string) string { return filepath.Join(hopHome, "keys", name+".host") }

// call sends one request and passes the output on while it arrives.
func call(ctx context.Context, name, key, hostFile string, m Machine, req Request, out, errOut io.Writer) (int, error) {
	line, err := json.Marshal(req)
	if err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-a", "-x",
		"-i", key, "-p", strconv.Itoa(m.Port), "-l", m.User,
		"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes",
		"-o", "PreferredAuthentications=publickey",
		"-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlias=hop-"+name, "-o", "HostKeyAlgorithms=ssh-ed25519",
		"-o", "UserKnownHostsFile="+sshConfigQuote(hostFile), "-o", "GlobalKnownHostsFile=/dev/null", "-o", "UpdateHostKeys=no",
		"-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ClearAllForwardings=yes",
		"-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4",
		"--", m.Address)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	var sshErr bytes.Buffer
	cmd.Stderr = &sshErr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	stdin.Write(append(line, '\n'))

	var last *Frame
	dec := json.NewDecoder(stdout)
	for {
		var f Frame
		if dec.Decode(&f) != nil {
			break
		}
		if len(f.Out) > 0 {
			out.Write(f.Out)
		}
		if len(f.Err) > 0 {
			errOut.Write(f.Err)
		}
		if f.Done || f.Error != "" {
			last = &f
			break
		}
	}
	stdin.Close()
	io.Copy(io.Discard, stdout)
	cmd.Wait()
	switch {
	case last == nil && ctx.Err() != nil:
		return 0, ctx.Err()
	case last == nil:
		msg := strings.TrimSpace(sshErr.String())
		if msg == "" {
			msg = "it did not answer like hop"
		}
		return 0, fmt.Errorf("can't talk to %s: %s", name, msg)
	case last.Error != "":
		return 0, errors.New(last.Error)
	}
	return last.Code, nil
}

func sshConfigQuote(p string) string { return `"` + strings.ReplaceAll(p, "%", "%%") + `"` }

func callMachine(ctx context.Context, name string, req Request, out, errOut io.Writer) (int, error) {
	machines, err := loadMachines()
	if err != nil {
		return 0, err
	}
	m, ok := machines[name]
	if !ok {
		return 0, fmt.Errorf("there is no machine %q; see `hop list`", name)
	}
	return call(ctx, name, keyPath(name), knownHostPath(name), m, req, out, errOut)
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
	m := Machine{Address: code.Address, Port: code.Port, User: code.User}
	if _, err := call(ctx, name, once, knownHostPath(name), m, Request{Op: "pair", Key: pub, Client: client}, io.Discard, io.Discard); err != nil {
		return "", err
	}
	// The code is used up now, so keep the key even if the next step fails.
	ok = true
	if err := updateMachines(func(all map[string]Machine) error { all[name] = m; return nil }); err != nil {
		return "", err
	}
	if _, err := callMachine(ctx, name, Request{Op: "info"}, io.Discard, io.Discard); err != nil {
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
