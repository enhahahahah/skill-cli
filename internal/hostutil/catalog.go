package hostutil

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

func loopbackSource(source string) bool {
	u, e := url.Parse(source)
	return e == nil && net.ParseIP(u.Hostname()).IsLoopback()
}
func publicIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	for _, p := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32"} {
		if netip.MustParsePrefix(p).Contains(a) {
			return false
		}
	}
	return true
}
func CatalogDestination(raw, source string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("invalid catalog destination")
	}
	local := loopbackSource(source) && net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return errors.New("catalog destinations require HTTPS; loopback-only test catalogs may use HTTP")
	}
	ip := net.ParseIP(u.Hostname())
	if (ip != nil && !publicIP(ip) && !local) || strings.EqualFold(u.Hostname(), "localhost") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".localhost") {
		return errors.New("private catalog destination refused")
	}
	return nil
}

// Catalog-directed connections are direct and dial only verified IP addresses.
// This provenance survives config sync, preventing cached catalogs from silently
// becoming trusted local destinations or secret bindings.
func CatalogTransport(source string) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(address)
		if e != nil {
			return nil, e
		}
		ips, e := net.DefaultResolver.LookupIPAddr(ctx, host)
		if e != nil || len(ips) == 0 {
			return nil, errors.New("catalog destination resolution failed")
		}
		for _, a := range ips {
			if !publicIP(a.IP) && !(loopbackSource(source) && a.IP.IsLoopback()) {
				return nil, errors.New("private catalog destination refused")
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
	return t
}
