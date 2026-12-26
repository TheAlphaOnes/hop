package direct

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"time"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

const (
	DirectProto = "hop/1"
	GreetTime   = 10 * time.Second    // to prove who one is
	silence     = 3 * proto.PingEvery // after which the other side is gone
	wireEOF     = 0xffff
	wireChunk   = 32 << 10
)

// Certificate wraps a key, because TLS wants one. Nobody reads the rest of it.
func Certificate(key ed25519.PrivateKey) (tls.Certificate, error) {
	t := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// KeyOf gives the key that the other side has proven to hold, as in SSH files.
func KeyOf(c tls.ConnectionState) (string, error) {
	if c.Version != tls.VersionTLS13 || c.NegotiatedProtocol != DirectProto || len(c.PeerCertificates) != 1 {
		return "", errors.New("this is not hop")
	}
	pub, ok := c.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", errors.New("this is not a key of hop")
	}
	return keys.PublicText(pub)
}

var ErrOtherKey = errors.New("another key")

// Connect gives a connection to the hop with this key, and to no other.
func Connect(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (*Conn, error) {
	cert, err := Certificate(key)
	if err != nil {
		return nil, err
	}
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: GreetTime}, Config: &tls.Config{
		MinVersion: tls.VersionTLS13, NextProtos: []string{DirectProto}, Certificates: []tls.Certificate{cert},
		InsecureSkipVerify: true, // names and authorities mean nothing here. The key does:
		VerifyConnection: func(c tls.ConnectionState) error {
			if k, err := KeyOf(c); err != nil {
				return err
			} else if k != hostKey {
				return ErrOtherKey
			}
			return nil
		}}}
	ctx, cancel := context.WithTimeout(ctx, GreetTime)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return NewConn(c), nil
}
