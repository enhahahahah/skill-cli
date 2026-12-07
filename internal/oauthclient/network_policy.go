package oauthclient

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

// NetworkPolicy is operator-owned local configuration. Origins are exact,
// including ports. It never permits disabling certificate verification.
type NetworkPolicy struct {
	AllowedOrigins []string `json:"allowed_origins"`
	AllowedCIDRs   []string `json:"allowed_cidrs,omitempty"`
	CAFile         string   `json:"ca_file,omitempty"`
	Proxy          string   `json:"proxy,omitempty"`
	ProxyDNS       bool     `json:"proxy_dns,omitempty"`
}

func networkOrigin(raw string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("invalid OAuth network URL")
	}
	host := strings.ToLower(u.Hostname())
	if strings.ContainsAny(host, "*%") {
		return "", errors.New("OAuth network origins require exact hosts without wildcards or zones")
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port != "" && !((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
		host += ":" + port
	}
	return strings.ToLower(u.Scheme) + "://" + host, nil
}
func (p *NetworkPolicy) validate(resource string) error {
	if p == nil {
		return nil
	}
	bad := func() error {
		return fault("CONFIG_ERROR", "invalid local OAuth network policy", "Use exact HTTPS origins, explicit private CIDRs and a credential-free HTTP(S) proxy; remote configuration cannot set this policy.")
	}
	if len(p.AllowedOrigins) == 0 || len(p.AllowedOrigins) > 32 || len(p.AllowedCIDRs) > 32 || len(p.CAFile) > 4096 {
		return bad()
	}
	seen := map[string]bool{}
	for _, raw := range p.AllowedOrigins {
		u, e := url.Parse(raw)
		origin, e2 := networkOrigin(raw)
		if e != nil || e2 != nil || secureURL(raw, localResource(resource)) != nil || u.RawQuery != "" || (u.Path != "" && u.Path != "/") || seen[origin] {
			return bad()
		}
		seen[origin] = true
	}
	for _, raw := range p.AllowedCIDRs {
		if _, e := netip.ParsePrefix(raw); e != nil {
			return bad()
		}
	}
	if p.Proxy != "" {
		u, e := url.Parse(p.Proxy)
		if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "http" && u.Scheme != "https") {
			return bad()
		}
	}
	if p.ProxyDNS && p.Proxy == "" {
		return bad()
	}
	return p.checkEndpoint(resource, localResource(resource))
}
func hardDeniedIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	a = a.Unmap()
	if a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() {
		return true
	}
	// Azure WireServer is a platform metadata/control endpoint despite its public address.
	if a == netip.MustParseAddr("168.63.129.16") {
		return true
	}
	for _, raw := range []string{"100.100.100.200/32", "192.0.0.192/32", "fd00:ec2::254/128", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32"} {
		if netip.MustParsePrefix(raw).Contains(a) {
			return true
		}
	}
	return false
}
func (p *NetworkPolicy) checkEndpoint(raw string, local bool) error {
	if secureURL(raw, local) != nil {
		return errors.New("unsafe OAuth network endpoint")
	}
	origin, e := networkOrigin(raw)
	if e != nil {
		return e
	}
	allowed := false
	for _, candidate := range p.AllowedOrigins {
		o, _ := networkOrigin(candidate)
		if origin == o {
			allowed = true
			break
		}
	}
	if !allowed {
		return errors.New("OAuth endpoint is outside the local origin allowlist")
	}
	u, _ := url.Parse(raw)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, blocked := range []string{"metadata.google.internal", "metadata.goog", "instance-data.ec2.internal", "metadata.azure.com", "metadata.tencentyun.com", "metadata.aliyun.com"} {
		if host == blocked {
			return errors.New("platform metadata OAuth hosts are denied")
		}
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !p.permitsIP(ip, local) {
		return errors.New("platform metadata and link-local OAuth destinations are denied")
	}
	return nil
}
func (p *NetworkPolicy) permitsIP(ip net.IP, local bool) bool {
	if hardDeniedIP(ip) {
		return false
	}
	if allowedIP(ip, local) {
		return true
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	// Exceptions apply only to real private/loopback addresses, never reserved
	// documentation, multicast or platform addresses.
	if !a.IsPrivate() && !a.IsLoopback() {
		return false
	}
	for _, raw := range p.AllowedCIDRs {
		prefix, _ := netip.ParsePrefix(raw)
		if prefix.Contains(a) {
			return true
		}
	}
	return false
}
func (p *NetworkPolicy) resolve(ctx context.Context, address string, local bool) ([]string, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil {
		return nil, errors.New("invalid OAuth dial address")
	}
	ips, e := net.DefaultResolver.LookupIPAddr(ctx, host)
	if e != nil || len(ips) == 0 {
		return nil, errors.New("OAuth destination resolution failed")
	}
	out := make([]string, 0, len(ips))
	for _, a := range ips {
		if !p.permitsIP(a.IP, local) {
			return nil, errors.New("OAuth destination IP is outside policy")
		}
		out = append(out, net.JoinHostPort(a.IP.String(), port))
	}
	return out, nil
}
func dialChecked(ctx context.Context, addresses []string) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	for _, address := range addresses {
		if c, e := d.DialContext(ctx, "tcp", address); e == nil {
			return c, nil
		}
	}
	return nil, errors.New("OAuth connection failed")
}
func (p *NetworkPolicy) proxyTunnel(ctx context.Context, target string, roots *x509.CertPool, local bool) (net.Conn, error) {
	proxy, _ := url.Parse(p.Proxy)
	address := proxy.Host
	if proxy.Port() == "" {
		port := "80"
		if proxy.Scheme == "https" {
			port = "443"
		}
		address = net.JoinHostPort(proxy.Hostname(), port)
	}
	addresses, e := p.resolve(ctx, address, local)
	if e != nil {
		return nil, e
	}
	c, e := dialChecked(ctx, addresses)
	if e != nil {
		return nil, e
	}
	success := false
	defer func() {
		if !success {
			c.Close()
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c.SetDeadline(deadline)
	rawConnection := c
	stop := context.AfterFunc(ctx, func() { rawConnection.Close() })
	defer stop()
	if proxy.Scheme == "https" {
		secure := tls.Client(c, &tls.Config{RootCAs: roots, ServerName: proxy.Hostname(), MinVersion: tls.VersionTLS12})
		if e = secure.HandshakeContext(ctx); e != nil {
			return nil, errors.New("OAuth proxy TLS verification failed")
		}
		c = secure
	}
	if _, e = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); e != nil {
		return nil, errors.New("OAuth CONNECT failed")
	}
	reader := bufio.NewReader(io.LimitReader(c, 32<<10))
	response, e := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if e != nil || response.StatusCode != 200 || reader.Buffered() != 0 {
		return nil, errors.New("OAuth proxy rejected bounded CONNECT")
	}
	c.SetDeadline(time.Time{})
	success = true
	return c, nil
}
func policyRoundTripper(resource string, p *NetworkPolicy, bounded, oneShot bool) (http.RoundTripper, error) {
	if p == nil {
		transport := newHTTPClient(localResource(resource)).Transport
		if oneShot {
			configureOneShot(transport.(*boundedTransport).next.(*http.Transport))
		}
		if bounded {
			return transport, nil
		}
		return transport.(*boundedTransport).next, nil
	}
	if e := p.validate(resource); e != nil {
		return nil, e
	}
	roots, e := x509.SystemCertPool()
	if e != nil || roots == nil {
		roots = x509.NewCertPool()
	}
	if p.CAFile != "" {
		info, e := os.Stat(p.CAFile)
		if e != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, fault("CONFIG_ERROR", "invalid local OAuth CA file", "Use a regular PEM CA file of at most 1 MiB.")
		}
		f, e := os.Open(p.CAFile)
		if e != nil {
			return nil, fault("CONFIG_ERROR", "cannot read local OAuth CA file", "Check the trusted local CA path.")
		}
		data, e := io.ReadAll(io.LimitReader(f, (1<<20)+1))
		f.Close()
		if e != nil || len(data) > 1<<20 || !roots.AppendCertsFromPEM(data) {
			return nil, fault("CONFIG_ERROR", "invalid or oversized local OAuth CA bundle", "Supply a PEM CA bundle of at most 1 MiB.")
		}
	}
	local := localResource(resource)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if oneShot {
		configureOneShot(transport)
	}
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if p.Proxy != "" && p.ProxyDNS {
			return p.proxyTunnel(ctx, address, roots, local)
		}
		addresses, e := p.resolve(ctx, address, local)
		if e != nil {
			return nil, e
		}
		if p.Proxy != "" {
			return p.proxyTunnel(ctx, addresses[0], roots, local)
		}
		return dialChecked(ctx, addresses)
	}
	var next http.RoundTripper = transport
	if bounded {
		next = &boundedTransport{next: transport, local: local}
	}
	return &policyTransport{next: next, policy: p, local: local}, nil
}

func configureOneShot(transport *http.Transport) {
	transport.DisableKeepAlives = true
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	transport.Protocols = protocols
	transport.ForceAttemptHTTP2 = false
}

func newPolicyHTTPClient(resource string, p *NetworkPolicy) (*http.Client, error) {
	transport, e := policyRoundTripper(resource, p, true, false)
	if e != nil {
		return nil, e
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("OAuth redirects refused") }}, nil
}

// NewResourceTransport applies the same trusted network policy to actual MCP
// traffic. Metadata's 1MiB/20s limits must never truncate long-lived MCP/SSE.
// Resource origins are pinned even when the policy also allows an issuer.
func NewResourceTransport(resource string, p *NetworkPolicy) (http.RoundTripper, error) {
	return newResourceTransport(resource, p, false)
}

// NewOpenAPIResourceTransport applies local OAuth network rules to business requests.
// Paginated requests use one HTTP connection per page.
func NewOpenAPIResourceTransport(resource string, p *NetworkPolicy, oneShot bool) (http.RoundTripper, error) {
	return newResourceTransport(resource, p, oneShot)
}

func newResourceTransport(resource string, p *NetworkPolicy, oneShot bool) (http.RoundTripper, error) {
	if p != nil {
		copy := *p
		copy.AllowedOrigins = append([]string(nil), p.AllowedOrigins...)
		copy.AllowedCIDRs = append([]string(nil), p.AllowedCIDRs...)
		p = &copy
	}
	if secureURL(resource, localResource(resource)) != nil {
		return nil, errors.New("unsafe OAuth resource URL")
	}
	transport, e := policyRoundTripper(resource, p, false, oneShot)
	if e != nil {
		return nil, e
	}
	origin, e := networkOrigin(resource)
	if e != nil {
		return nil, e
	}
	return &resourceTransport{next: transport, origin: origin, local: localResource(resource)}, nil
}

type resourceTransport struct {
	next   http.RoundTripper
	origin string
	local  bool
}

func (t *resourceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	origin, e := networkOrigin(r.URL.String())
	if e != nil || origin != t.origin || secureURL(r.URL.String(), t.local) != nil {
		return nil, errors.New("OAuth resource origin change refused")
	}
	return t.next.RoundTrip(r)
}
func (t *resourceTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

type policyTransport struct {
	next   http.RoundTripper
	policy *NetworkPolicy
	local  bool
}

func (t *policyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if e := t.policy.checkEndpoint(r.URL.String(), t.local); e != nil {
		return nil, e
	}
	return t.next.RoundTrip(r)
}
func (t *policyTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
func (m *Manager) httpClient() (*http.Client, error) {
	return newPolicyHTTPClient(m.resource, m.cfg.Network)
}
func (m *Manager) browserDestination(ctx context.Context, raw string) error {
	p := m.cfg.Network
	if p == nil {
		return validateBrowserDestination(ctx, raw, localResource(m.resource))
	}
	if e := p.checkEndpoint(raw, localResource(m.resource)); e != nil {
		return e
	}
	if p.ProxyDNS {
		return nil
	}
	u, _ := url.Parse(raw)
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	_, e := p.resolve(ctx, net.JoinHostPort(u.Hostname(), port), localResource(m.resource))
	return e
}
