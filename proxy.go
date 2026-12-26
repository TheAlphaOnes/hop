package main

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
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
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
	proxyLater = "hop-proxy.invalid:1"
	insideHop  = "/.hop/hop"
	insideDoor = "/.hop/proxy"
	maxSeen    = 200 // hosts in the log, for each outcome
	maxConns   = 256
)

func startProxy(s *Spec) (*proxy, error) {
	if s.Host || len(s.Logins) == 0 && (s.Network || len(s.Hosts) == 0) {
		return nil, nil
	}
	p := &proxy{spec: s, token: "hop-" + randomHex(24), seen: map[string]bool{}, many: map[bool]int{}}
	var l net.Listener
	var err error
	if runtime.GOOS == "linux" { // the sandbox has a network of its own
		p.addr = proxyLater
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

func (p *proxy) close() {
	if p != nil {
		p.server.Close()
	}
}

// env tells the programs in the sandbox where the way out is.
func (p *proxy) env() map[string]string {
	env := map[string]string{}
	if !p.spec.Network && len(p.spec.Hosts) > 0 {
		for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			env[name] = "http://hop:" + p.token + "@" + p.addr
		}
		env["NO_PROXY"], env["no_proxy"] = "localhost,127.0.0.1,::1", "localhost,127.0.0.1,::1"
		env["NODE_USE_ENV_PROXY"] = "1"
	}
	for _, name := range p.spec.Logins {
		if l, ok := loadLogin(name); ok {
			for k, v := range harnesses[name].env("http://"+p.addr+"/"+name, p.token, l.Key) {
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
	var no *Problem
	if errors.As(err, &no) && no.Code == forbidden {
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
		audit(p.spec.Who, "network", p.spec.ID+" "+addr, outcome)
	}
}

func reach(ctx context.Context, rules []string, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, problem(badRequest, "%q is not a host and a port", addr)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !slices.ContainsFunc(rules, func(r string) bool { return hostMatches(r, host, port) }) {
		return nil, problem(forbidden, "%s is not allowed; the owner of the machine can allow it with `hop network`", addr)
	}
	d := &net.Dialer{Timeout: 20 * time.Second}
	if _, err := netip.ParseAddr(host); err == nil { // the owner named this address
		return d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	err = problem(forbidden, "%s leads to a private address; the owner can allow that address itself", host)
	for _, ip := range ips {
		if !public(ip) {
			continue
		}
		var conn net.Conn
		// The address, not the name: another answer of the DNS can't change it.
		if conn, err = d.DialContext(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

var notPublic = func() []netip.Prefix {
	var all []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32"} {
		all = append(all, netip.MustParsePrefix(s))
	}
	return all
}()

// public leaves out the machine itself, the home network, Tailscale, and the
// place where clouds keep their keys.
func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(ip) })
}

var hostRe = regexp.MustCompile(`^(\*\.)?([a-z0-9_]([a-z0-9_-]{0,62})\.)+[a-z][a-z0-9-]{0,62}$`)

// cleanHost reads a rule: example.com, *.example.com, an address, and a port.
// Without a port it means 80 and 443.
func cleanHost(rule string) (string, error) {
	rule = strings.ToLower(strings.TrimSpace(rule))
	host, port := rule, ""
	if _, err := netip.ParseAddr(rule); err != nil {
		if h, p, err := net.SplitHostPort(rule); err == nil {
			host, port = h, p
			if n, err := net.LookupPort("tcp", p); err != nil || n == 0 {
				return "", fmt.Errorf("%q has no good port", rule)
			}
		}
	}
	host = strings.TrimSuffix(host, ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip = ip.Unmap(); ip.IsLoopback() || ip.IsUnspecified() {
			return "", fmt.Errorf("%s would be the sandbox's own network; use the address that this machine has in your network", rule)
		}
		host = ip.String()
	} else if !hostRe.MatchString(host) {
		return "", fmt.Errorf("%q is not a host; write it like github.com, *.github.com or 192.168.1.20:8080", rule)
	}
	if port == "" {
		return host, nil
	}
	return net.JoinHostPort(host, port), nil
}

func hostMatches(rule, host, port string) bool {
	want, wantPort := rule, ""
	if _, err := netip.ParseAddr(rule); err != nil {
		if h, p, err := net.SplitHostPort(rule); err == nil {
			want, wantPort = h, p
		}
	}
	if wantPort != port && (wantPort != "" || port != "80" && port != "443") {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		allowed, err := netip.ParseAddr(want)
		return err == nil && allowed == ip.Unmap()
	}
	if end, wild := strings.CutPrefix(want, "*"); wild {
		return strings.HasSuffix(host, end) && len(host) > len(end)
	}
	return host == want
}

// model passes a request to the API of an agent, with the real key in place of
// the token. Only for what an agent needs: the key itself may open more.
func (p *proxy) model(w http.ResponseWriter, r *http.Request) {
	name, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	h, known := harnesses[name]
	bearer, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case !known || !slices.Contains(p.spec.Logins, name):
		http.Error(w, "hop: there is nothing here", http.StatusNotFound)
		return
	case !p.is(r.Header.Get("X-Api-Key")) && !p.is(bearer):
		http.Error(w, "hop: this way out belongs to a sandbox", http.StatusUnauthorized)
		return
	case !h.may(r.Method, path):
		p.note(name+" "+r.Method+" "+shorten(path), true, "refused")
		http.Error(w, "hop: agents can't use this part of the API", http.StatusForbidden)
		return
	}
	login, ok := loadLogin(name) // each time, so that hop logout counts at once
	if !ok {
		http.Error(w, "hop: the owner took this login away", http.StatusUnauthorized)
		return
	}
	base, err := url.Parse(login.address(h))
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

// runInside is the first program in a Linux sandbox that has a proxy. It opens
// a port there, leaves a copy of itself to serve it, and becomes the command.
func runInside(args []string) error {
	if len(args) == 1 && args[0] == "--serve" {
		l, err := net.FileListener(os.NewFile(3, "port"))
		if err != nil {
			return err
		}
		for {
			c, err := l.Accept()
			if err != nil {
				return err
			}
			go func() {
				defer c.Close()
				if out, err := net.Dial("unix", insideDoor); err == nil {
					defer out.Close()
					splice(c, c, out)
				}
			}()
		}
	}
	if len(args) == 0 {
		return errors.New("there is no command")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port, err := l.(*net.TCPListener).File() // a copy, that outlives this program
	if err != nil {
		return err
	}
	server := exec.Command(insideHop, "inside", "--serve")
	server.ExtraFiles = []*os.File{port}
	server.Env = []string{}
	server.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // signals are for the command
	if err := server.Start(); err != nil {
		return err
	}
	addr := l.Addr().String()
	put := func(list []string) []string {
		out := make([]string, len(list))
		for i, s := range list {
			out[i] = strings.ReplaceAll(s, proxyLater, addr)
		}
		return out
	}
	args = put(args)
	program := args[0]
	if !strings.Contains(program, "/") {
		if program, err = exec.LookPath(program); err != nil {
			return err
		}
	}
	return syscall.Exec(program, args, put(os.Environ()))
}

// Login is a key that the owner gave to hop. No sandbox ever sees it.
type Login struct {
	Key string `json:"key"`
	URL string `json:"url,omitempty"` // of a gateway, in place of the real API
}

func (l Login) address(h harness) string {
	if l.URL != "" {
		return l.URL
	}
	return h.api
}

func loginsPath() string { return filepath.Join(hopHome, "logins.json") }

func loadLogin(name string) (Login, bool) {
	all := map[string]Login{}
	if err := loadJSON(loginsPath(), &all); err != nil {
		return Login{}, false
	}
	l, ok := all[name]
	return l, ok
}

func updateLogins(fn func(map[string]Login)) error {
	unlock, err := lock("logins")
	if err != nil {
		return err
	}
	defer unlock()
	all := map[string]Login{}
	if err := loadJSON(loginsPath(), &all); err != nil {
		return err
	}
	fn(all)
	return saveJSON(loginsPath(), all)
}
