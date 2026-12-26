package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"
)

// The direct way: hop talks to hop, without SSH. TLS 1.3 of Go encrypts, and
// each side knows the exact key of the other from the pairing. There are no
// certificates to buy or to trust, and no passwords.

const (
	directProto = "hop/1"
	greetTime   = 10 * time.Second // to prove who one is
	silence     = 3 * pingEvery    // after which the other side is gone
	wireEOF     = 0xffff
	wireChunk   = 32 << 10
)

// viaDirect marks a code and a machine that work without SSH.
const viaDirect = "direct"

const (
	maxStrangers = 32  // connections that did not prove who they are yet
	maxVisits    = 128 // connections of paired computers
)

// wire carries bytes in pieces with their length, so that there is room for a
// sign of life (length 0) and for an end of one direction (wireEOF).
type wire struct {
	net.Conn
	mu     sync.Mutex // of writing
	r      *bufio.Reader
	rest   int
	eof    bool
	closed chan struct{}
	once   sync.Once
}

func newWire(c net.Conn) *wire {
	w := &wire{Conn: c, r: bufio.NewReaderSize(c, wireChunk+2), closed: make(chan struct{})}
	go func() {
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-w.closed:
				return
			case <-t.C:
				if w.mark(0) != nil {
					w.Close()
					return
				}
			}
		}
	}()
	return w
}

func (w *wire) mark(n uint16) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.Conn.Write(binary.BigEndian.AppendUint16(nil, n))
	return err
}

func (w *wire) Write(p []byte) (int, error) {
	done := 0
	for len(p) > 0 {
		n := min(len(p), wireChunk)
		w.mu.Lock()
		_, err := w.Conn.Write(append(binary.BigEndian.AppendUint16(make([]byte, 0, n+2), uint16(n)), p[:n]...))
		w.mu.Unlock()
		if err != nil {
			return done, err
		}
		p, done = p[n:], done+n
	}
	return done, nil
}

func (w *wire) header() (int, error) {
	w.Conn.SetReadDeadline(time.Now().Add(silence))
	var b [2]byte
	if _, err := io.ReadFull(w.r, b[:]); err != nil {
		if err == io.EOF { // without the sign for it, this is a lost connection
			err = io.ErrUnexpectedEOF
		}
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(b[:]))
	if n > wireChunk && n != wireEOF {
		return 0, errors.New("bad data")
	}
	return n, nil
}

func (w *wire) Read(p []byte) (int, error) {
	for w.rest == 0 {
		if w.eof {
			return 0, io.EOF
		}
		n, err := w.header()
		if err != nil {
			return 0, err
		}
		if n == wireEOF {
			w.eof = true
			continue
		}
		w.rest = n
	}
	w.Conn.SetReadDeadline(time.Now().Add(silence))
	n, err := w.r.Read(p[:min(len(p), w.rest)])
	w.rest -= n
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// gone waits, after the end of the data, until the other side leaves.
func (w *wire) gone() {
	for w.eof {
		if n, err := w.header(); err != nil || n != 0 {
			return
		}
	}
}

// welcome tells a client that it is let in. TLS alone does not: a client can
// think that it is connected before the machine has looked at its key.
func (w *wire) welcome() error { return w.mark(0) }

// awaitWelcome gives the reason when the machine did not let this one in.
func (w *wire) awaitWelcome() error {
	w.Conn.SetReadDeadline(time.Now().Add(greetTime))
	var hello [2]byte
	if _, err := io.ReadFull(w.r, hello[:]); err != nil {
		return err
	}
	if hello != [2]byte{} {
		return errors.New("it did not answer like hop")
	}
	return nil
}

func (w *wire) CloseWrite() error { return w.mark(wireEOF) }

func (w *wire) Close() error {
	w.once.Do(func() { close(w.closed) })
	return w.Conn.Close()
}

// certificate wraps a key, because TLS wants one. Nobody reads the rest of it.
func certificate(key ed25519.PrivateKey) (tls.Certificate, error) {
	t := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// keyOf gives the key that the other side has proven to hold, as in SSH files.
func keyOf(c tls.ConnectionState) (string, error) {
	if c.Version != tls.VersionTLS13 || c.NegotiatedProtocol != directProto || len(c.PeerCertificates) != 1 {
		return "", errors.New("this is not hop")
	}
	pub, ok := c.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", errors.New("this is not a key of hop")
	}
	return wireKey(pub)
}

func wireKey(pub ed25519.PublicKey) (string, error) {
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.Marshal()), nil
}

func readPrivateKey(path string) (ed25519.PrivateKey, error) {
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

var errOtherKey = errors.New("another key")

// connect gives a connection to the hop with this key, and to no other.
func connect(ctx context.Context, address, hostKey string, key ed25519.PrivateKey) (*wire, error) {
	cert, err := certificate(key)
	if err != nil {
		return nil, err
	}
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: greetTime}, Config: &tls.Config{
		MinVersion: tls.VersionTLS13, NextProtos: []string{directProto}, Certificates: []tls.Certificate{cert},
		InsecureSkipVerify: true, // names and authorities mean nothing here. The key does:
		VerifyConnection: func(c tls.ConnectionState) error {
			if k, err := keyOf(c); err != nil {
				return err
			} else if k != hostKey {
				return errOtherKey
			}
			return nil
		}}}
	ctx, cancel := context.WithTimeout(ctx, greetTime)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return newWire(c), nil
}

// dialDirect never fails by itself: like with ssh, close tells what was wrong.
func dialDirect(ctx context.Context, t target, req Request) (*link, error) {
	key, err := readPrivateKey(t.key)
	if err != nil {
		return nil, err
	}
	host, err := os.ReadFile(t.hostFile)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(host))
	if len(fields) != 3 {
		return nil, fmt.Errorf("%s is damaged", t.hostFile)
	}
	l := &link{target: t, out: bufio.NewReader(strings.NewReader(""))}
	w, err := connect(ctx, net.JoinHostPort(t.Address, strconv.Itoa(t.Port)), fields[2], key)
	if err == nil {
		if err = w.awaitWelcome(); err != nil {
			w.Close()
		}
	}
	if err != nil {
		l.failed = directProblem(t.name, err)
		return l, nil
	}
	stop := context.AfterFunc(ctx, func() { w.Close() })
	l.wire, l.in, l.out = w, wireInput{w}, bufio.NewReaderSize(w, 64<<10)
	l.done = func() { stop(); w.Close() }
	req.V, req.Machine = protocolVersion, ""
	(&lines{w: w}).send(req) // a failure shows when reading
	return l, nil
}

// wireInput ends only one direction when it is closed.
type wireInput struct{ *wire }

func (w wireInput) Close() error { return w.CloseWrite() }

func directProblem(name string, err error) *Problem {
	var remote *net.OpError
	switch {
	case errors.Is(err, errOtherKey):
		return problem(wrongHost, "can't talk to %s: it has another key than when you paired it. If the machine was not set up again, somebody may be in between", name)
	case errors.As(err, &remote) && remote.Op == "remote error":
		return problem(noAccess, "can't talk to %s: it doesn't accept this computer any more", name)
	case errors.Is(err, syscall.ECONNREFUSED):
		return problem(unreachable, "can't talk to %s: hop doesn't listen there; run `hop serve` on it", name)
	}
	return problem(unreachable, "can't talk to %s: %v", name, err)
}

func serveKeyPath() string { return filepath.Join(hopHome, "serve.key") }
func servePidPath() string { return filepath.Join(hopHome, "serve.pid") }
func serveLogPath() string { return filepath.Join(hopHome, "serve.log") }

// serveKey is what this machine proves itself with. It is made once.
func serveKey() (ed25519.PrivateKey, error) {
	unlock, err := lock("machine")
	if err != nil {
		return nil, err
	}
	defer unlock()
	key, err := readPrivateKey(serveKeyPath())
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	if _, key, err = ed25519.GenerateKey(rand.Reader); err != nil {
		return nil, err
	}
	return key, writePrivateKey(serveKeyPath(), key)
}

// visitor finds who has this key: a code that waits, or a paired computer.
func visitor(key string) (kind, id string, err error) {
	s, err := loadState()
	if err != nil {
		return "", "", err
	}
	for id, p := range s.Peers {
		if p.Key == key {
			return "peer", id, nil
		}
	}
	for id, k := range s.PairKeys {
		if expires, ok := s.Pairs[id]; ok && k == key && time.Now().Before(expires) {
			return "pair", id, nil
		}
	}
	return "", "", errors.New("unknown key")
}

// serveDirect listens until ctx ends. What runs in sessions goes on after that.
func serveDirect(ctx context.Context, listen string, ready func(net.Addr)) error {
	key, err := serveKey()
	if err != nil {
		return err
	}
	cert, err := certificate(key)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer l.Close()
	context.AfterFunc(ctx, func() { l.Close() })
	conf := &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{directProto}, Certificates: []tls.Certificate{cert},
		ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true,
		VerifyConnection: func(c tls.ConnectionState) error {
			k, err := keyOf(c)
			if err != nil {
				return err
			}
			_, _, err = visitor(k)
			return err
		}}
	ready(l.Addr())
	strangers, visits := make(chan struct{}, maxStrangers), make(chan struct{}, maxVisits)
	for {
		c, err := l.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			time.Sleep(100 * time.Millisecond) // such as too many open files
			continue
		}
		select {
		case strangers <- struct{}{}:
		default: // full of people who don't say who they are
			c.Close()
			continue
		}
		go func() {
			known := sync.OnceFunc(func() { <-strangers })
			defer known()
			defer c.Close()
			c.SetDeadline(time.Now().Add(greetTime))
			t := tls.Server(c, conf)
			if t.HandshakeContext(ctx) != nil {
				return
			}
			k, err := keyOf(t.ConnectionState())
			if err != nil {
				return
			}
			kind, id, err := visitor(k)
			if err != nil {
				return
			}
			select {
			case visits <- struct{}{}:
				defer func() { <-visits }()
			default:
				return
			}
			known()
			c.SetDeadline(time.Time{})
			if err := receive(t, kind, id); err != nil {
				fmt.Fprintln(os.Stderr, time.Now().Format(time.DateTime), printable(err.Error()))
			}
		}()
	}
}

// receive gives a connection to a gate of its own, as sshd does.
func receive(c net.Conn, kind, id string) error {
	w := newWire(c)
	defer w.Close()
	if err := w.welcome(); err != nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--home", hopHome, "gate", "--"+kind, id)
	cmd.Env = plainEnv()
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	left := make(chan struct{})
	go func() {
		defer close(left)
		io.Copy(in, w)
		in.Close()
		io.Copy(io.Discard, w) // the gate may have ended before its input did
		w.gone()
		w.Close() // so that the gate can't wait for somebody who left
	}()
	io.Copy(w, out)
	out.Close()
	cmd.Wait()
	w.CloseWrite()
	<-left // the client leaves first, so that nothing on its way is lost
	return nil
}

// plainEnv is what sshd would give. The variables of the terminal in which the
// owner started this, and the secrets in them, are nothing for a gate.
func plainEnv() []string {
	var env []string
	for _, name := range []string{"HOME", "USER", "LOGNAME", "SHELL", "PATH", "LANG", "TZ", "TMPDIR", "XDG_RUNTIME_DIR"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// serving says whether hop serve runs for this folder, and gives the lock for
// it if not.
func serving() (free *os.File, err error) {
	f, err := os.OpenFile(filepath.Join(hopHome, "serve.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return f, nil
	}
	f.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, nil
	}
	return nil, err
}

// ownAddress is where this computer itself reaches what listens there.
func ownAddress(listen string) string {
	host, port, _ := net.SplitHostPort(listen)
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// startServing makes sure that hop listens, and that it is this one.
func startServing(listen string) (string, error) {
	key, err := serveKey()
	if err != nil {
		return "", err
	}
	hostKey, err := wireKey(key.Public().(ed25519.PublicKey))
	if err != nil {
		return "", err
	}
	ended := make(chan struct{})
	free, err := serving()
	if err != nil {
		return "", err
	}
	if free != nil {
		free.Close()
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		log, err := os.OpenFile(serveLogPath(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return "", err
		}
		defer log.Close()
		cmd := exec.Command(exe, "--home", hopHome, "serve", "--listen", listen)
		cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = plainEnv(), "/", log, log
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return "", err
		}
		go func() { cmd.Wait(); close(ended) }()
	}
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	for range 50 {
		var w *wire
		if w, err = connect(context.Background(), ownAddress(listen), hostKey, stranger); err == nil {
			w.Close()
			return hostKey, nil
		}
		select {
		case <-ended:
			b, _ := os.ReadFile(serveLogPath())
			return "", fmt.Errorf("hop can't listen: %s", strings.TrimPrefix(strings.TrimSpace(string(b)), "hop: "))
		case <-time.After(50 * time.Millisecond):
		}
	}
	return "", fmt.Errorf("hop does not answer at %s (%v); if `hop serve` runs with another address, end it with `hop serve --stop`", ownAddress(listen), err)
}

func stopServing() error {
	free, err := serving()
	if err != nil {
		return err
	}
	if free != nil {
		free.Close()
		return errors.New("hop serve does not run")
	}
	b, err := os.ReadFile(servePidPath())
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid < 2 {
		return fmt.Errorf("%s is damaged", servePidPath())
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return err
	}
	for range 100 {
		if free, err := serving(); err != nil || free != nil {
			if free != nil {
				free.Close()
			}
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("hop serve did not end")
}

func serveCommand() *cobra.Command {
	var listen string
	var stop bool
	c := &cobra.Command{Use: "serve", Short: "Let paired computers in without SSH (hop share --direct starts this)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if stop {
				return stopServing()
			}
			if listen == "" {
				set, err := loadSettings()
				if err != nil {
					return err
				}
				listen = set.get("listen")
			} else if err := checkListen(listen); err != nil {
				return err
			}
			free, err := serving()
			if err != nil {
				return err
			}
			if free == nil {
				return errors.New("hop serve runs already; end it with `hop serve --stop`")
			}
			defer free.Close()
			if err := writeAtomic(servePidPath(), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
				return err
			}
			return serveDirect(cmd.Context(), listen, func(a net.Addr) {
				fmt.Printf("hop listens on %s. Only paired computers get in.\n", a)
			})
		}}
	c.Flags().StringVar(&listen, "listen", "", "address and port (default from `hop config listen`)")
	c.Flags().BoolVar(&stop, "stop", false, "end the hop serve that runs. Jobs go on")
	return c
}
