package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"testing"
)

func genKey() (ed25519.PrivateKey, string, error) {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	line, err := publicLine(k)
	return k, line, err
}

func TestCodeRefusesOptions(t *testing.T) {
	k, line, _ := genKey()
	good := Code{ID: "a", Name: "box", User: "me", Address: "box.example.com", Port: 22, HostKey: line[len("ssh-ed25519 "):], Seed: k.Seed()}
	if got, err := parseCode(good.String()); err != nil || got.Address != good.Address {
		t.Fatal(got, err)
	}
	for _, change := range []func(*Code){
		func(c *Code) { c.Address = "-oProxyCommand=id" },
		func(c *Code) { c.User = "-oProxyCommand=id" },
		func(c *Code) { c.Name = "../../x" },
		func(c *Code) { c.HostKey = "x\nevil" },
		func(c *Code) { c.Port = 0 },
	} {
		c := good
		change(&c)
		if _, err := parseCode(c.String()); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func TestCleanPublicKey(t *testing.T) {
	_, line, _ := genKey()
	if got, err := cleanPublicKey(line); err != nil || got != line {
		t.Fatal(got, err)
	}
	if _, err := cleanPublicKey(line + "\n" + line); err == nil {
		t.Error("accepted two keys")
	}
	if got, err := cleanPublicKey(`command="id" ` + line); err == nil && got != line {
		t.Error("kept an option")
	}
}

func TestWorkspaceLimits(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	hopHome = filepath.Join(dir, "state")
	if err := checkShared(filepath.Join(dir, "work"), true); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"/", dir, filepath.Join(hopHome)} {
		if checkShared(bad, true) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
