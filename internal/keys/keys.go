// Package keys has the keys of both sides, and the code that brings them together.
package keys

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/TheAlphaOnes/hop/internal/store"
)

func PublicText(pub ed25519.PublicKey) (string, error) {
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.Marshal()), nil
}

func ReadPrivateKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k, err := ssh.ParseRawPrivateKey(b)
	if err != nil {
		return nil, err
	}
	key, ok := k.(*ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("not an ed25519 key")
	}
	return *key, nil
}

func PublicLine(k ed25519.PrivateKey) (string, error) {
	pub, err := ssh.NewPublicKey(k.Public())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))), nil
}

func WritePrivateKey(path string, k ed25519.PrivateKey) error {
	block, err := ssh.MarshalPrivateKey(k, "hop")
	if err != nil {
		return err
	}
	return store.WriteAtomic(path, pem.EncodeToMemory(block), 0o600)
}

// CleanPublicKey also stops extra lines or options from being smuggled in.
func CleanPublicKey(s string) (string, error) {
	pub, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(s))
	if err != nil || len(bytes.TrimSpace(rest)) > 0 || pub.Type() != ssh.KeyAlgoED25519 {
		return "", errors.New("bad public key")
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))), nil
}
