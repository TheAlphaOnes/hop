//go:build linux || darwin

package machine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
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
	maxStrangers = 128  // connections that did not prove who they are yet
	maxFromOne   = 32   // of these, from one address. A harness can begin many at once
	maxVisits    = 1024 // connections of paired computers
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
// ready learns where, and why there is no QUIC if it can't listen on UDP.
func ServeDirect(ctx context.Context, listen string, ready func(at net.Addr, noQUIC error)) error {
	key, err := serveKey()
	if err != nil {
		return err
	}
	door, err := direct.NewDoor(key, func(key string) error {
		_, _, err := visitor(key)
		return err
	})
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer l.Close()
	context.AfterFunc(ctx, func() { l.Close() })
	visits := make(chan struct{}, maxVisits)
	overUDP := &strangers{waiting: map[string]int{}, refused: map[string]int{}} // places of its own: junk there keeps nobody out of TCP
	go overUDP.report(ctx)
	strangers := &strangers{waiting: map[string]int{}, refused: map[string]int{}}
	go strangers.report(ctx)
	// admit hands who is let in to a gate, over either transport.
	admit := func(w gateConn, kind, id string) {
		select {
		case visits <- struct{}{}:
			defer func() { <-visits }()
		default:
			return
		}
		if err := receive(w, kind, id); err != nil {
			fmt.Fprintln(os.Stderr, time.Now().Format(time.DateTime), proto.Printable(err.Error()))
		}
	}
	// UDP beside TCP, for QUIC. Without it, TCP still works.
	_, stop, noQUIC := direct.ListenQUIC(ctx, l.Addr().String(), key, func(key string) error {
		_, _, err := visitor(key)
		return err
	}, overUDP, func(w *direct.Stream, key string) {
		defer w.Close()
		if kind, id, err := visitor(key); err == nil {
			admit(w, kind, id)
		}
	})
	if noQUIC == nil {
		defer stop()
	}
	ready(l.Addr(), noQUIC)
	go func() {
		if err := startAgainAside(); err != nil {
			fmt.Fprintln(os.Stderr, time.Now().Format(time.DateTime), "can't start the jobs again:", err)
		}
	}()
	for {
		c, err := l.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			time.Sleep(100 * time.Millisecond) // such as too many open files
			continue
		}
		from := source(c.RemoteAddr())
		if !strangers.enter(from) {
			c.Close()
			continue
		}
		go func() {
			known := sync.OnceFunc(func() { strangers.leave(from) })
			defer known()
			defer c.Close()
			conn, key, err := door.Greet(ctx, c)
			if err != nil {
				// Who just hung up was not refused: the slower try of a client does.
				if !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
					strangers.refuse(from)
				}
				return
			}
			kind, id, err := visitor(key)
			if err != nil {
				return
			}
			known()
			w := direct.NewConn(conn)
			defer w.Close()
			admit(w, kind, id)
		}()
	}
}

// gateConn is a connection to hand to a gate, over TCP or QUIC.
type gateConn interface {
	io.ReadWriteCloser
	Welcome() error
	CloseWrite() error
	Gone()
}

// receive gives a connection to a gate of its own, as sshd does.
func receive(w gateConn, kind, id string) error {
	if err := w.Welcome(); err != nil {
		return nil
	}
	// A client that tries several ways leaves the slower ones without a word. A
	// gate for each of those would be a process for nothing.
	first := make([]byte, 1)
	if _, err := io.ReadFull(w, first); err != nil {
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
		io.Copy(in, io.MultiReader(bytes.NewReader(first), w))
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

// servingPID is the process of hop serve, or 0 when it does not run.
func servingPID() int {
	free, err := Serving()
	if err != nil || free != nil {
		if free != nil {
			free.Close()
		}
		return 0
	}
	b, _ := os.ReadFile(ServePidPath())
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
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

// AnswersQUIC says whether hop serve answers over UDP at listen. It asks with a
// key that nobody knows: to be refused by the right machine is an answer.
func AnswersQUIC(ctx context.Context, listen string) bool {
	key, err := serveKey()
	if err != nil {
		return false
	}
	hostKey, err := keys.PublicText(key.Public().(ed25519.PublicKey))
	if err != nil {
		return false
	}
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	w, proven, err := direct.ConnectQUIC(ctx, ownAddress(listen), hostKey, stranger)
	if err == nil {
		w.Close()
	}
	return proven
}

// StopServing ends hop serve, also for the time after a restart.
func StopServing() error {
	removed, err := serveService.remove()
	if err != nil {
		return err
	}
	free, err := Serving()
	if err != nil {
		return err
	}
	if free != nil {
		free.Close()
		if removed {
			return nil
		}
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
