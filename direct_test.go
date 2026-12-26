package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDirect(t *testing.T) {
	r := pairedVia(t, true)
	addr := "127.0.0.1:" + r.port
	if out := r.ok(r.agent, "run", "box", "echo hi"); out != "hi\n" {
		t.Fatal(out)
	}
	line, err := os.ReadFile(filepath.Join(r.agent, "keys", "box.host"))
	if err != nil {
		t.Fatal(err)
	}
	hostKey := strings.Fields(string(line))[2]

	// refused says whether the machine lets this key in.
	refused := func(t *testing.T, path string) {
		t.Helper()
		key, err := readPrivateKey(path)
		if err != nil {
			t.Fatal(err)
		}
		w, err := connect(context.Background(), addr, hostKey, key)
		if err != nil {
			return
		}
		defer w.Close()
		w.Write([]byte(`{"v":1,"op":"info"}` + "\n"))
		if b, _ := io.ReadAll(w); len(b) > 0 {
			t.Fatalf("a stranger got: %s", b)
		}
	}
	t.Run("stranger", func(t *testing.T) {
		k, _, err := newKey()
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(r.dir, "stranger")
		if err := writePrivateKey(path, k); err != nil {
			t.Fatal(err)
		}
		refused(t, path)
	})
	t.Run("no certificate", func(t *testing.T) {
		c, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{directProto}})
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if b, _ := io.ReadAll(c); len(b) > 0 {
			t.Fatalf("got %q", b)
		}
	})
	t.Run("old TLS", func(t *testing.T) {
		c, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{directProto}, MaxVersion: tls.VersionTLS12})
		if err == nil {
			c.Close()
			t.Fatal("TLS 1.2 works")
		}
	})
	t.Run("code only pairs", func(t *testing.T) {
		code, err := parseCode(r.share())
		if err != nil {
			t.Fatal(err)
		}
		w, err := connect(context.Background(), addr, hostKey, ed25519.NewKeyFromSeed(code.Seed))
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		w.Write([]byte(`{"v":1,"op":"start","command":["true"]}` + "\n"))
		b, _ := bufio.NewReader(w).ReadBytes('\n')
		if !bytes.Contains(b, []byte("only be used to pair")) {
			t.Fatalf("%s", b)
		}
	})
	t.Run("strangers don't lock friends out for long", func(t *testing.T) {
		var idle []net.Conn
		for range 60 {
			if c, err := net.Dial("tcp", addr); err == nil {
				idle = append(idle, c)
			}
		}
		for _, c := range idle {
			c.Close()
		}
		for range 50 {
			if _, err := r.hop(r.agent, "run", "box", "true"); err == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("nobody gets in any more")
	})
	t.Run("new address", func(t *testing.T) {
		r.fails("doesn't answer there", r.agent, "address", "box", "127.0.0.1:1")
		r.fails("hop serve", r.agent, "run", "box", "true")
		r.ok(r.agent, "address", "box", addr)
	})
	t.Run("revoke", func(t *testing.T) {
		key := filepath.Join(r.agent, "keys", "box")
		id := strings.Fields(r.ok(r.target, "peers"))[0]
		r.ok(r.target, "revoke", id)
		r.fails("doesn't accept", r.agent, "run", "box", "true")
		refused(t, key)
	})
}

// share starts the server by itself, and says what is wrong when it can't.
func TestShareStartsServing(t *testing.T) {
	r := newRigVia(t, true)
	r.ok(r.target, "serve", "--stop")
	r.server.Wait()
	t.Cleanup(func() { r.hop(r.target, "serve", "--stop") })

	l, err := net.Listen("tcp", "127.0.0.1:"+r.port)
	if err != nil {
		t.Fatal(err)
	}
	r.fails("address already in use", r.target, "share", "--direct", "--dir", r.ws)
	l.Close()

	r.ok(r.target, "config", "connect", "direct")
	out := r.ok(r.target, "share", "--dir", r.ws) // finds the address in listen
	if !strings.Contains(out, "127.0.0.1 (port "+r.port+", direct") {
		t.Fatal(out)
	}
	r.ok(r.agent, "add", "--name", "box", r.share())
	r.ok(r.agent, "info", "box")
	r.fails("runs already", r.target, "serve")
	r.ok(r.target, "serve", "--stop")
	r.fails("hop doesn't listen there", r.agent, "info", "box")
}

// On a Mac, a sandboxed command can read the variables of other programs.
func TestPlainEnv(t *testing.T) {
	t.Setenv("OWNER_SECRET", "TOPSECRET")
	if env := strings.Join(plainEnv(), "\n"); strings.Contains(env, "TOPSECRET") || !strings.Contains(env, "HOME=") {
		t.Fatal(env)
	}
}

func TestWire(t *testing.T) {
	a, b := net.Pipe()
	x, y := newWire(a), newWire(b)
	defer x.Close()
	defer y.Close()
	data := bytes.Repeat([]byte("0123456789"), 20000)
	go func() {
		x.mark(0)
		x.Write(data)
		x.mark(0)
		x.CloseWrite()
	}()
	got, err := io.ReadAll(y)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	go func() { y.Write([]byte("back")); y.Close() }() // no end, so it is a loss
	if got, err := io.ReadAll(x); string(got) != "back" || err == nil {
		t.Fatalf("%q %v", got, err)
	}
	c, d := net.Pipe()
	z := newWire(c)
	defer z.Close()
	go d.Write([]byte{0xf0, 0x00})
	if _, err := z.Read(make([]byte, 1)); err == nil {
		t.Fatal("too long a piece is taken")
	}
}

func TestSettings(t *testing.T) {
	r := newRig(t)
	r.fails("there is no setting", r.target, "config", "colour", "red")
	for name, bad := range map[string]string{"connect": "telnet", "listen": "example.com:1", "code-minutes": "600", "ssh-port": "0", "address": "a b", "name": "a b"} {
		r.fails(name, r.target, "config", name, bad)
	}
	r.ok(r.target, "config", "code-minutes", "3")
	r.ok(r.target, "config", "name", "attic")
	if out := r.ok(r.target, "config"); !strings.Contains(out, "3 *") || !strings.Contains(out, "attic *") {
		t.Fatal(out)
	}
	r.share()
	r.change(func(s *State) {
		for _, expires := range s.Pairs {
			if left := time.Until(expires); left > 3*time.Minute || left < 2*time.Minute {
				t.Fatalf("the code works for %s", left)
			}
		}
	})
	r.ok(r.target, "config", "code-minutes", "--reset")
	if out := r.ok(r.target, "config", "code-minutes"); out != "10\n" {
		t.Fatal(out)
	}
	path := filepath.Join(r.target, "settings.json")
	b, _ := json.Marshal(map[string]string{"code-minutes": "99999"})
	os.WriteFile(path, b, 0o600)
	out, err := exec.Command(r.bin, "--home", r.target, "config").CombinedOutput()
	if err == nil {
		t.Fatalf("a bad file is taken: %s", out)
	}
}
