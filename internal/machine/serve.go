package machine

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/TheAlphaOnes/hop/internal/direct"
	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

const (
	maxStrangers = 32  // connections that did not prove who they are yet
	maxVisits    = 128 // connections of paired computers
)

func serveKeyPath() string { return filepath.Join(store.Home, "serve.key") }

func ServePidPath() string { return filepath.Join(store.Home, "serve.pid") }

func serveLogPath() string { return filepath.Join(store.Home, "serve.log") }

// serveKey is what this machine proves itself with. It is made once.
func serveKey() (ed25519.PrivateKey, error) {
	unlock, err := store.Lock("machine")
	if err != nil {
		return nil, err
	}
	defer unlock()
	key, err := keys.ReadPrivateKey(serveKeyPath())
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	if _, key, err = ed25519.GenerateKey(rand.Reader); err != nil {
		return nil, err
	}
	return key, keys.WritePrivateKey(serveKeyPath(), key)
}

// visitor finds who has this key: a code that waits, or a paired computer.
func visitor(key string) (kind, id string, err error) {
	s, err := LoadState()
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

// ServeDirect listens until ctx ends. What runs in sessions goes on after that.
func ServeDirect(ctx context.Context, listen string, ready func(net.Addr)) error {
	key, err := serveKey()
	if err != nil {
		return err
	}
	cert, err := direct.Certificate(key)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer l.Close()
	context.AfterFunc(ctx, func() { l.Close() })
	conf := &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{direct.DirectProto}, Certificates: []tls.Certificate{cert},
		ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true,
		VerifyConnection: func(c tls.ConnectionState) error {
			k, err := direct.KeyOf(c)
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
			c.SetDeadline(time.Now().Add(direct.GreetTime))
			t := tls.Server(c, conf)
			if t.HandshakeContext(ctx) != nil {
				return
			}
			k, err := direct.KeyOf(t.ConnectionState())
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
				fmt.Fprintln(os.Stderr, time.Now().Format(time.DateTime), proto.Printable(err.Error()))
			}
		}()
	}
}

// receive gives a connection to a gate of its own, as sshd does.
func receive(c net.Conn, kind, id string) error {
	w := direct.NewConn(c)
	defer w.Close()
	if err := w.Welcome(); err != nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--home", store.Home, "gate", "--"+kind, id)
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
		w.Gone()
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

// Serving says whether hop serve runs for this folder, and gives the lock for
// it if not.
func Serving() (free *os.File, err error) {
	f, err := os.OpenFile(filepath.Join(store.Home, "serve.lock"), os.O_CREATE|os.O_RDWR, 0o600)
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
	hostKey, err := keys.PublicText(key.Public().(ed25519.PublicKey))
	if err != nil {
		return "", err
	}
	ended := make(chan struct{})
	free, err := Serving()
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
		cmd := exec.Command(exe, "--home", store.Home, "serve", "--listen", listen)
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
		var w *direct.Conn
		if w, err = direct.Connect(context.Background(), ownAddress(listen), hostKey, stranger); err == nil {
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

func StopServing() error {
	free, err := Serving()
	if err != nil {
		return err
	}
	if free != nil {
		free.Close()
		return errors.New("hop serve does not run")
	}
	b, err := os.ReadFile(ServePidPath())
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid < 2 {
		return fmt.Errorf("%s is damaged", ServePidPath())
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return err
	}
	for range 100 {
		if free, err := Serving(); err != nil || free != nil {
			if free != nil {
				free.Close()
			}
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("hop serve did not end")
}
