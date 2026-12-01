package oauthclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

// OAuth discovery may point at a separate authorization server. Validate every
// URL and the actual dial address; never send provider credentials to discovery.
func newHTTPClient(local bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil // Resolve and check the destination ourselves, including on refresh.
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, errors.New("OAuth destination resolution failed")
		}
		if len(ips) == 0 {
			return nil, errors.New("OAuth destination has no addresses")
		}
		for _, a := range ips {
			if !allowedIP(a.IP, local) {
				return nil, errors.New("private OAuth destination refused")
			}
		}
		var last error
		for _, a := range ips {
			conn, e := dialer.DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
			if e == nil {
				return conn, nil
			}
			last = e
		}
		return nil, last
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: &boundedTransport{next: t, local: local}, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("OAuth redirects refused; use the final metadata endpoint")
	}}
}

var reservedNetworks = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"),
}

func allowedIP(ip net.IP, local bool) bool {
	if hardDeniedIP(ip) {
		return false
	}
	if local && ip.IsLoopback() {
		return true
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	for _, p := range reservedNetworks {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
func validateBrowserDestination(ctx context.Context, raw string, local bool) error {
	if secureURL(raw, local) != nil {
		return errors.New("unsafe authorization URL")
	}
	u, _ := url.Parse(raw)
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	if err != nil || len(ips) == 0 {
		return errors.New("authorization host resolution failed")
	}
	for _, ip := range ips {
		if !allowedIP(ip.IP, local) {
			return errors.New("private authorization host refused")
		}
	}
	return nil
}

type boundedTransport struct {
	next  http.RoundTripper
	local bool
}

func (t *boundedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if secureURL(r.URL.String(), t.local) != nil {
		return nil, errors.New("unsafe OAuth endpoint refused")
	}
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	resp.Body = &limitedBody{ReadCloser: resp.Body, remaining: 1 << 20}
	return resp, nil
}

type limitedBody struct {
	io.ReadCloser
	remaining int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, errors.New("OAuth response exceeds 1 MiB")
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, e := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	return n, e
}

func (t *boundedTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
