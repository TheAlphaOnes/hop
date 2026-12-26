package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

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
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	userRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,62}$`)
	addrRe = regexp.MustCompile(`^[A-Za-z0-9:][A-Za-z0-9.:-]{0,252}$`)
)

func (c Code) validate() error {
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
	case !nameRe.MatchString(c.Name):
		return fmt.Errorf("bad machine name %q", c.Name)
	case !userRe.MatchString(c.User):
		return fmt.Errorf("bad user name %q", c.User)
	case !addrRe.MatchString(c.Address):
		return fmt.Errorf("bad address %q", c.Address)
	case c.Via != "" && c.Via != viaDirect:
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

func parseCode(s string) (Code, error) {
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
	return c, c.validate()
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func randomID() string { return randomHex(4) } // short, for people to type
func longID() string   { return randomHex(8) }

func publicLine(k ed25519.PrivateKey) (string, error) {
	pub, err := ssh.NewPublicKey(k.Public())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))), nil
}

func writePrivateKey(path string, k ed25519.PrivateKey) error {
	block, err := ssh.MarshalPrivateKey(k, "hop")
	if err != nil {
		return err
	}
	return writeAtomic(path, pem.EncodeToMemory(block), 0o600)
}

// cleanPublicKey also stops extra lines or options from being smuggled in.
func cleanPublicKey(s string) (string, error) {
	pub, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(s))
	if err != nil || len(bytes.TrimSpace(rest)) > 0 || pub.Type() != ssh.KeyAlgoED25519 {
		return "", errors.New("bad public key")
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))), nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// gateLine lets a key start the hop gate and nothing else.
func gateLine(kind, id, pub string, expires time.Time) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = realPath(exe); err != nil {
		return "", err
	}
	cmd := fmt.Sprintf("%s --home %s gate --%s %s", shellQuote(exe), shellQuote(hopHome), kind, id)
	if strings.ContainsAny(cmd, "\"\\\n\r") {
		return "", errors.New("hop's own path has a quote or backslash in it; move hop")
	}
	opts := "restrict"
	if !expires.IsZero() {
		opts += `,expiry-time="` + expires.Local().Format("20060102150405") + `"`
	}
	return fmt.Sprintf(`%s,command="%s" %s hop-%s-%s`, opts, cmd, pub, kind, id), nil
}

// editAuthorizedKeys drops the lines that end in one of the tags, and adds
// one. All other lines stay as they are. The caller holds the state lock.
func editAuthorizedKeys(path, add string, dropTags ...string) error {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSuffix(string(old), "\n"), "\n") {
		drop := false
		for _, tag := range dropTags {
			drop = drop || strings.HasSuffix(strings.TrimSpace(line), " "+tag)
		}
		if !drop {
			out = append(out, line)
		}
	}
	if len(old) == 0 {
		out = nil
	}
	if add != "" {
		out = append(out, add)
	}
	text := strings.Join(out, "\n")
	if text != "" {
		text += "\n"
	}
	// Another program may have changed the file since. Better to fail than to
	// take somebody's access away.
	if now, err := os.ReadFile(path); err == nil && !bytes.Equal(now, old) {
		return fmt.Errorf("%s changed in this moment; try again", path)
	}
	return writeAtomic(path, []byte(text), mode)
}
