package keys

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Direct marks a code and a machine that work without SSH.
const Direct = "direct"

// Code is what `hop share` prints and `hop add` reads.
type Code struct {
	ID      string `json:"i"`
	Name    string `json:"n"`
	User    string `json:"u"`
	Address string `json:"a"`
	Port    int    `json:"p"`
	HostKey string `json:"h"`           // ssh-ed25519 key of the machine, base64
	Seed    []byte `json:"s"`           // one-time private key
	Via     string `json:"v,omitempty"` // direct, or nothing for SSH
}

var (
	NameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	userRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,62}$`)
	AddrRe = regexp.MustCompile(`^[A-Za-z0-9:][A-Za-z0-9.:-]{0,252}$`)
)

func (c Code) Validate() error {
	key, err := base64.StdEncoding.DecodeString(c.HostKey)
	if err != nil {
		return errors.New("the code has a bad machine key")
	}
	pub, err := ssh.ParsePublicKey(key)
	switch {
	case err != nil || pub.Type() != ssh.KeyAlgoED25519:
		return errors.New("the code has a bad machine key")
	case len(c.Seed) != ed25519.SeedSize:
		return errors.New("the code has a bad secret")
	case !NameRe.MatchString(c.Name):
		return fmt.Errorf("bad machine name %q", c.Name)
	case !userRe.MatchString(c.User):
		return fmt.Errorf("bad user name %q", c.User)
	case !AddrRe.MatchString(c.Address):
		return fmt.Errorf("bad address %q", c.Address)
	case c.Via != "" && c.Via != Direct:
		return errors.New("this code is from a newer hop; update hop on this computer")
	case c.Port < 1 || c.Port > 65535:
		return fmt.Errorf("bad port %d", c.Port)
	}
	return nil
}

func (c Code) String() string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return "hop_" + base64.RawURLEncoding.EncodeToString(append(sum[:4], b...))
}

func ParseCode(s string) (Code, error) {
	var c Code
	s = strings.Join(strings.Fields(s), "")
	raw, ok := strings.CutPrefix(s, "hop_")
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if !ok || err != nil || len(b) < 5 {
		return c, errors.New("this is not a complete hop code; copy it again")
	}
	sum := sha256.Sum256(b[4:])
	if !bytes.Equal(sum[:4], b[:4]) {
		return c, errors.New("this code is damaged or cut off; copy it again")
	}
	if err := json.Unmarshal(b[4:], &c); err != nil {
		return c, err
	}
	return c, c.Validate()
}
