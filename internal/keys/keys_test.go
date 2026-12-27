package keys

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"slices"
	"strings"
	"testing"
)

func genKey() (ed25519.PrivateKey, string, error) {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	line, err := PublicLine(k)
	return k, line, err
}

func TestCodeRefusesOptions(t *testing.T) {
	k, line, _ := genKey()
	good := Code{ID: "a", Name: "box", User: "me", Address: "box.example.com", Port: 22, HostKey: line[len("ssh-ed25519 "):], Seed: k.Seed()}
	if got, err := ParseCode(good.String()); err != nil || got.Address != good.Address {
		t.Fatal(got, err)
	}
	for _, change := range []func(*Code){
		func(c *Code) { c.Address = "-oProxyCommand=id" },
		func(c *Code) { c.User = "-oProxyCommand=id" },
		func(c *Code) { c.Name = "../../x" },
		func(c *Code) { c.HostKey = "x\nevil" },
		func(c *Code) { c.Port = 0 },
		func(c *Code) { c.Also = []string{"-oProxyCommand=id:22"} },
		func(c *Code) { c.Also = []string{"box"} },
		func(c *Code) { c.Also = []string{"box:0"} },
		func(c *Code) { c.Also = slices.Repeat([]string{"box:22"}, 9) },
	} {
		c := good
		change(&c)
		if _, err := ParseCode(c.String()); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func TestCodeAddresses(t *testing.T) {
	k, line, _ := genKey()
	c := Code{ID: "a", Name: "box", User: "me", Address: "box", Port: 22, HostKey: line[len("ssh-ed25519 "):], Seed: k.Seed()}
	// As a hop before this one wrote it, and as this one reads it.
	if strings.Contains(string(must(base64.RawURLEncoding.DecodeString(c.String()[4:]))), `"o"`) {
		t.Fatal("a code with one address changed")
	}
	c.Also = []string{"192.168.1.5:22", "[::1]:4670"}
	if got, err := ParseCode(c.String()); err != nil || !slices.Equal(got.Also, c.Also) {
		t.Fatal(got, err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestCleanPublicKey(t *testing.T) {
	_, line, _ := genKey()
	if got, err := CleanPublicKey(line); err != nil || got != line {
		t.Fatal(got, err)
	}
	if _, err := CleanPublicKey(line + "\n" + line); err == nil {
		t.Error("accepted two keys")
	}
	if got, err := CleanPublicKey(`command="id" ` + line); err == nil && got != line {
		t.Error("kept an option")
	}
}
