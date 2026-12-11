package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"
)

// errBlockedTarget marks a connection refused because its destination is not public.
var errBlockedTarget = errors.New("destination is a private or internal network address")

// nonPublicPrefixes lists ranges that netip's helpers do not already classify
// as private, loopback, link-local, multicast or unspecified.
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this" network
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, includes broadcast
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 can reach IPv4 private ranges
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
}

// isPublicAddr reports whether an end-to-end test may connect to addr.
// Docker service names, the LAN, loopback and cloud metadata (169.254.169.254)
// all resolve to addresses rejected here.
func isPublicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// egressPolicy decides whether the browser may open a connection to a resolved address.
type egressPolicy func(netip.AddrPort) bool

func publicOnly(target netip.AddrPort) bool { return isPublicAddr(target.Addr()) }

// checkPublicHost rejects a base URL host early, so the user gets a clear error
// before a browser starts. The egress proxy enforces the same rule on every
// connection, which also covers redirects, page scripts and DNS rebinding.
func checkPublicHost(ctx context.Context, resolver *net.Resolver, host string) error {
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if !isPublicAddr(addr) {
			return ErrBehatBlockedTarget
		}
		return nil
	}

	addrs, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("%w: host %q cannot be resolved", ErrBehatInvalid, host)
	}
	for _, addr := range addrs {
		if !isPublicAddr(addr) {
			return ErrBehatBlockedTarget
		}
	}
	return nil
}

// egressProxy is a forward HTTP proxy the headless browser must use. Its dialer
// checks the address actually being connected to, after DNS resolution.
type egressProxy struct {
	listener  net.Listener
	server    *http.Server
	dialer    *net.Dialer
	transport *http.Transport

	mu      sync.Mutex
	tunnels map[net.Conn]struct{}
	blocked []string
}

func startEgressProxy(policy egressPolicy) (*egressProxy, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}

	p := &egressProxy{listener: listener, tunnels: map[net.Conn]struct{}{}}
	p.dialer = &net.Dialer{
		Timeout: behatStepTimeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)
			if err != nil || !policy(netip.AddrPortFrom(target.Addr().Unmap(), target.Port())) {
				return errBlockedTarget
			}
			return nil
		},
	}
	p.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           p.dialer.DialContext,
		ResponseHeaderTimeout: behatStepTimeout,
		IdleConnTimeout:       30 * time.Second,
	}

	forward := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL = r.In.URL
			r.Out.Host = r.In.Host
		},
		Transport: p.transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.reject(w, r.URL.Host, err)
		},
	}

	p.server = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodConnect:
				p.tunnel(w, r)
			case r.URL.IsAbs() && (r.URL.Scheme == "http" || r.URL.Scheme == "https"):
				forward.ServeHTTP(w, r)
			default:
				http.Error(w, "unsupported proxy request", http.StatusBadRequest)
			}
		}),
		ReadHeaderTimeout: behatStepTimeout,
	}
	go func() { _ = p.server.Serve(listener) }()

	return p, nil
}

// URL is the value for Chromium's --proxy-server flag.
func (p *egressProxy) URL() string { return "http://" + p.listener.Addr().String() }

// Blocked returns the hosts whose connections were refused, in order.
func (p *egressProxy) Blocked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.blocked...)
}

func (p *egressProxy) Close() {
	_ = p.server.Close()
	p.transport.CloseIdleConnections()
	p.mu.Lock()
	defer p.mu.Unlock()
	for conn := range p.tunnels {
		_ = conn.Close()
	}
}

func (p *egressProxy) reject(w http.ResponseWriter, host string, err error) {
	if errors.Is(err, errBlockedTarget) {
		p.mu.Lock()
		p.blocked = append(p.blocked, host)
		p.mu.Unlock()
		http.Error(w, "Blocked by Story2Gherkin: end-to-end tests may not access private or internal network addresses.", http.StatusForbidden)
		return
	}
	http.Error(w, "upstream connection failed", http.StatusBadGateway)
}

func (p *egressProxy) tunnel(w http.ResponseWriter, r *http.Request) {
	upstream, err := p.dialer.DialContext(r.Context(), "tcp", r.Host)
	if err != nil {
		p.reject(w, r.Host, err)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "tunneling unsupported", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = client.Close()
		_ = upstream.Close()
		return
	}

	p.track(client, upstream)
	go pipe(upstream, buffered.Reader, client, upstream)
	go pipe(client, upstream, client, upstream)
}

func (p *egressProxy) track(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, conn := range conns {
		p.tunnels[conn] = struct{}{}
	}
}

// pipe copies one direction of a tunnel and closes both ends when it stops.
func pipe(dst io.Writer, src io.Reader, a, b net.Conn) {
	_, _ = io.Copy(dst, src)
	_ = a.Close()
	_ = b.Close()
}
