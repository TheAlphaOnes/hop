package client

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

func AddMachine(ctx context.Context, text, name string) (string, error) {
	code, err := keys.ParseCode(text)
	if err != nil {
		return "", err
	}
	if name == "" {
		name = code.Name
	}
	if err := CheckNewName(name); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(store.Home, "keys"), 0o700); err != nil {
		return "", err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	pub, err := keys.PublicLine(key)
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
			forgetRoute(name)
		}
	}()
	if err := keys.WritePrivateKey(once, ed25519.NewKeyFromSeed(code.Seed)); err != nil {
		return "", err
	}
	if err := keys.WritePrivateKey(keyPath(name), key); err != nil {
		return "", err
	}
	if err := writeKnownHost(name, "ssh-ed25519 "+code.HostKey); err != nil {
		return "", err
	}
	client, _ := os.Hostname()
	client, _, _ = strings.Cut(client, ".")
	m := Machine{Address: code.Address, Port: code.Port, User: code.User, Via: code.Via}
	if err := m.setAddresses(append(m.Addresses(), code.Also...)); err != nil {
		return "", err
	}
	if _, err := Ask(ctx, Target{Name: name, key: once, hostFile: knownHostPath(name), Machine: m}, proto.Request{Op: "pair", Key: pub, Client: client}, nil); err != nil {
		if p := proto.AsProblem(err); p.Code == proto.NoAccess {
			return "", proto.NewProblem(proto.NoAccess, "%s. A code works once and for a short time; if it has expired or was used, run `hop share` again", p.Message)
		}
		return "", err
	}
	// The code is used up now, so keep the key even if the next step fails.
	ok = true
	if err := UpdateMachines(func(all map[string]Machine) error { all[name] = m; return nil }); err != nil {
		return "", err
	}
	if err := AskMachine(ctx, name, proto.Request{Op: "info"}, nil); err != nil {
		return "", fmt.Errorf("paired, but the first check failed: %w", err)
	}
	return name, nil
}

// writeKnownHost keeps the key of a machine under the name that ssh looks for.
func writeKnownHost(name, key string) error {
	return store.WriteAtomic(knownHostPath(name), []byte("hop-"+name+" "+strings.TrimSpace(key)+"\n"), 0o600)
}

// CheckNewName says why a machine can't get this name.
func CheckNewName(name string) error {
	all, err := loadMachines()
	if err != nil {
		return err
	}
	return checkNewName(all, name, "")
}

// checkNewName ignores one machine, which has the name now. Two names that differ
// only in their case would share their files on a Mac.
func checkNewName(all map[string]Machine, name, except string) error {
	if !keys.NameRe.MatchString(name) || name == "all" {
		return fmt.Errorf("%q can't be the name of a machine; use letters, digits, dots and dashes, such as my-phone", name)
	}
	for old := range all {
		if old != except && strings.EqualFold(old, name) {
			return fmt.Errorf("you already have a machine called %s; choose another name", old)
		}
	}
	return nil
}

// RenameMachine changes the name only here. The machine does not know it.
func RenameMachine(old, name string) error {
	if old == name {
		return nil
	}
	err := UpdateMachines(func(all map[string]Machine) error {
		m, ok := all[old]
		if !ok {
			return proto.NewProblem(proto.NotFound, "there is no machine %q; see `hop list`", old)
		}
		if err := checkNewName(all, name, old); err != nil {
			return err
		}
		line, err := os.ReadFile(knownHostPath(old))
		if err != nil {
			return err
		}
		_, key, _ := strings.Cut(string(line), " ")
		if err := os.Rename(keyPath(old), keyPath(name)); err != nil {
			return err
		}
		if err := writeKnownHost(name, key); err != nil {
			os.Rename(keyPath(name), keyPath(old))
			return err
		}
		os.Rename(routePath(old), routePath(name)) // only a memory: it may be gone
		os.Rename(seenPath(old), seenPath(name))
		os.Remove(routeLockPath(old))
		delete(all, old)
		all[name] = m
		return nil
	})
	if err == nil && !strings.EqualFold(old, name) {
		os.Remove(knownHostPath(old))
	}
	return err
}

func RemoveMachine(ctx context.Context, name string, force bool) error {
	if err := AskMachine(ctx, name, proto.Request{Op: "unpair"}, nil); err != nil && !force {
		return fmt.Errorf("%w\nto remove it only here, use --force, and then `hop revoke` on that machine", err)
	}
	return forgetMachine(name)
}
