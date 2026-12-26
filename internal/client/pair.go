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
	if !keys.NameRe.MatchString(name) {
		return "", fmt.Errorf("bad machine name %q", name)
	}
	machines, err := loadMachines()
	if err != nil {
		return "", err
	}
	if _, ok := machines[name]; ok {
		return "", fmt.Errorf("you already have a machine called %s; use --name for another name", name)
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
		}
	}()
	if err := keys.WritePrivateKey(once, ed25519.NewKeyFromSeed(code.Seed)); err != nil {
		return "", err
	}
	if err := keys.WritePrivateKey(keyPath(name), key); err != nil {
		return "", err
	}
	hostLine := "hop-" + name + " ssh-ed25519 " + code.HostKey + "\n"
	if err := store.WriteAtomic(knownHostPath(name), []byte(hostLine), 0o600); err != nil {
		return "", err
	}
	client, _ := os.Hostname()
	client, _, _ = strings.Cut(client, ".")
	m := Machine{Address: code.Address, Port: code.Port, User: code.User, Via: code.Via}
	if _, err := Ask(ctx, Target{name, once, knownHostPath(name), m}, proto.Request{Op: "pair", Key: pub, Client: client}, nil); err != nil {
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

func RemoveMachine(ctx context.Context, name string, force bool) error {
	if err := AskMachine(ctx, name, proto.Request{Op: "unpair"}, nil); err != nil && !force {
		return fmt.Errorf("%w\nto remove it only here, use --force, and then `hop revoke` on that machine", err)
	}
	return forgetMachine(name)
}
