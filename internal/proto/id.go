package proto

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
)

func RandomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func RandomID() string { return RandomHex(4) } // short, for people to type

func LongID() string { return RandomHex(8) }

var SessionRe = regexp.MustCompile(`^[0-9a-f]{16,64}$`)
