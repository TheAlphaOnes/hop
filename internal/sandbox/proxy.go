//go:build linux || darwin

package sandbox

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// proxy is the only way out of a sandbox without network. It lives in the
// keeper, so outside. It lets a command reach the hosts that the owner named,
// and adds the key of the owner to requests for the model of an agent.
type proxy struct {
	spec   *Spec
	token  string // proves that a request comes from the sandbox of this session
	addr   string // how the command reaches it
	server *http.Server

	mu   sync.Mutex
	seen map[string]bool
	many map[bool]int // refused or not
}

const (
	// On Linux only the inside of the sandbox knows the port.
	ProxyLater = "hop-proxy.invalid:1"
	insideHop  = "/.hop/hop"
	insideDoor = "/.hop/proxy"
	maxSeen    = 200 // hosts in the log, for each outcome
	maxConns   = 256
)

func StartProxy(s *Spec) (*proxy, error) {
	if len(s.Logins) == 0 && (s.Host || s.Network || len(s.Hosts) == 0) {
		return nil, nil
	}
	p := &proxy{spec: s, token: "hop-" + proto.RandomHex(24), seen: map[string]bool{}, many: map[bool]int{}}
	var l net.Listener
	var err error
	if runtime.GOOS == "linux" && !s.Host { // the sandbox has a network of its own
		p.addr = ProxyLater
		l, err = net.Listen("unix", "proxy")
	} else if l, err = net.Listen("tcp", "127.0.0.1:0"); err == nil {
		p.addr = l.Addr().String()
	}
	if err != nil {
		return nil, err
	}
	p.server = &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	go p.server.Serve(&fewConns{Listener: l, slots: make(chan struct{}, maxConns)})
	return p, nil
}

// fewConns lets no more than some connections in at once. The others wait.
type fewConns struct {
	net.Listener
	slots chan struct{}
}

type slotConn struct {
	net.Conn
	free func()
}

func (l *fewConns) Accept() (net.Conn, error) {
	l.slots <- struct{}{}
	free := sync.OnceFunc(func() { <-l.slots })
	c, err := l.Listener.Accept()
	if err != nil {
		free()
		return nil, err
	}
	return &slotConn{c, free}, nil
}

func (c *slotConn) Close() error {
	defer c.free()
	return c.Conn.Close()
}

func (c *slotConn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return nil
}

func (p *proxy) Close() {
	if p != nil {
		p.server.Close()
	}
}

// env tells the programs in the sandbox where the way out is.
func (p *proxy) env() map[string]string {
	env := map[string]string{}
	if !p.spec.Host && !p.spec.Network && len(p.spec.Hosts) > 0 {
		for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			env[name] = "http://hop:" + p.token + "@" + p.addr
		}
		env["NO_PROXY"], env["no_proxy"] = "localhost,127.0.0.1,::1", "localhost,127.0.0.1,::1"
		env["NODE_USE_ENV_PROXY"] = "1"
	}
	for _, name := range p.spec.Logins {
		if l, ok := agents.LoadLogin(name); ok {
			for k, v := range agents.All[name].Env("http://"+p.addr+"/"+name, p.token, l.Key) {
				env[k] = v
			}
		}
	}
	return env
}

func (p *proxy) is(token string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(p.token)) == 1
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect && !r.URL.IsAbs() {
		p.model(w, r)
		return
	}
	given, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Proxy-Authorization"), "Basic "))
	if !p.is(strings.TrimPrefix(string(given), "hop:")) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="hop"`)
		http.Error(w, "hop: this way out belongs to a sandbox", http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	if r.URL.Scheme != "http" {
		http.Error(w, "hop: only http and https", http.StatusBadRequest)
		return
	}
	(&httputil.ReverseProxy{
		Rewrite:      func(*httputil.ProxyRequest) {},
		Transport:    &http.Transport{DialContext: p.dial, DisableKeepAlives: true},
		ErrorHandler: refuse,
	}).ServeHTTP(w, r)
}

func refuse(w http.ResponseWriter, _ *http.Request, err error) {
	code := http.StatusBadGateway
	var no *proto.Problem
	if errors.As(err, &no) && no.Code == proto.Forbidden {
		code = http.StatusForbidden
	}
	http.Error(w, "hop: "+err.Error(), code)
}

func (p *proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	there, err := p.dial(r.Context(), "tcp", r.Host)
	if err != nil {
		refuse(w, r, err)
		return
	}
	defer there.Close()
	here, buffered, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer here.Close()
	io.WriteString(here, "HTTP/1.1 200 Connection established\r\n\r\n")
	splice(here, buffered.Reader, there)
}

// splice copies both ways until both sides are done.
func splice(a net.Conn, fromA io.Reader, b net.Conn) {
	var both sync.WaitGroup
	both.Add(2)
	send := func(to net.Conn, from io.Reader) {
		defer both.Done()
		io.Copy(to, from)
		if c, ok := to.(interface{ CloseWrite() error }); ok {
			c.CloseWrite()
		}
	}
	go send(b, fromA)
	go send(a, b)
	both.Wait()
}

// dial decides by the name, and then by the address behind it.
func (p *proxy) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	conn, err := reach(ctx, p.spec.Hosts, addr)
	if err != nil {
		p.note(addr, true, "refused or failed: "+err.Error())
	} else {
		p.note(addr, false, "allowed")
	}
	return conn, err
}

// note writes each host once for each outcome, so that a loop can't fill the log.
// What was refused can't push out what was allowed.
func (p *proxy) note(addr string, refused bool, outcome string) {
	key := fmt.Sprint(refused, " ", addr)
	p.mu.Lock()
	fresh := !p.seen[key] && p.many[refused] <= maxSeen
	if fresh {
		p.seen[key] = true
		if p.many[refused]++; p.many[refused] > maxSeen {
			addr, outcome = "more hosts", "not shown: "+outcome
		}
	}
	p.mu.Unlock()
	if fresh {
		audit.Note(p.spec.Who, "network", p.spec.ID+" "+addr, outcome)
	}
}

// model passes a request to the API of an agent, with the real key in place of
// the token. Only for what an agent needs: the key itself may open more.
func (p *proxy) model(w http.ResponseWriter, r *http.Request) {
	name, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	h, known := agents.All[name]
	bearer, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case !known || !slices.Contains(p.spec.Logins, name):
		http.Error(w, "hop: there is nothing here", http.StatusNotFound)
		return
	case !p.is(r.Header.Get("X-Api-Key")) && !p.is(bearer):
		http.Error(w, "hop: this way out belongs to a sandbox", http.StatusUnauthorized)
		return
	case !h.May(r.Method, path):
		p.note(name+" "+r.Method+" "+audit.Shorten(path), true, "refused")
		http.Error(w, "hop: agents can't use this part of the API", http.StatusForbidden)
		return
	}
	login, ok := agents.LoadLogin(name) // each time, so that hop logout counts at once
	if !ok {
		http.Error(w, "hop: the owner took this login away", http.StatusUnauthorized)
		return
	}
	base, err := url.Parse(login.Address(h))
	if err != nil {
		http.Error(w, "hop: the address of this login is broken", http.StatusBadGateway)
		return
	}
	p.note(name, false, "used the login")
	(&httputil.ReverseProxy{
		Rewrite: func(q *httputil.ProxyRequest) {
			q.Out.URL.Scheme, q.Out.URL.Host, q.Out.Host = base.Scheme, base.Host, base.Host
			q.Out.URL.Path, q.Out.URL.RawPath = strings.TrimSuffix(base.Path, "/")+path, ""
			q.Out.Header.Del("X-Api-Key")
			q.Out.Header.Del("Authorization")
			if isBearer {
				q.Out.Header.Set("Authorization", "Bearer "+login.Key)
			} else {
				q.Out.Header.Set("X-Api-Key", login.Key)
			}
		},
		FlushInterval: -1, // words come one by one
		ErrorHandler:  refuse,
	}).ServeHTTP(w, r)
}
