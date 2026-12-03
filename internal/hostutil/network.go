package hostutil

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var proxySettings struct {
	sync.RWMutex
	url, noProxy string
}

func ValidateProxy(raw string) error {
	if raw == "" {
		return nil
	}
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("proxy must be an HTTP(S) URL without credentials, query or path")
	}
	return nil
}
func SetProxy(raw, noProxy string) error {
	if e := ValidateProxy(raw); e != nil {
		return e
	}
	proxySettings.Lock()
	proxySettings.url = raw
	proxySettings.noProxy = noProxy
	proxySettings.Unlock()
	return nil
}
func Transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	proxySettings.RLock()
	raw, exclude := proxySettings.url, proxySettings.noProxy
	proxySettings.RUnlock()
	if raw != "" {
		u, _ := url.Parse(raw)
		t.Proxy = func(r *http.Request) (*url.URL, error) {
			if bypass(r.URL.Hostname(), exclude) {
				return nil, nil
			}
			return u, nil
		}
	}
	return t
}
func bypass(host, list string) bool {
	ip := net.ParseIP(host)
	if strings.EqualFold(host, "localhost") || ip.IsLoopback() {
		return true
	}
	for _, entry := range strings.Split(list, ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "*" {
			return true
		}
		if entry == "" {
			continue
		}
		if _, n, e := net.ParseCIDR(entry); e == nil && ip != nil && n.Contains(ip) {
			return true
		}
		entry = strings.TrimPrefix(entry, ".")
		if strings.EqualFold(host, entry) || strings.HasSuffix(strings.ToLower(host), "."+entry) {
			return true
		}
	}
	return false
}
func RemoteURL(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return errors.New("source must be HTTP(S) without user info, query or fragment")
	}
	if u.Scheme == "https" || u.Scheme == "http" {
		return nil
	}
	return errors.New("source requires HTTP or HTTPS")
}
func Fetch(ctx context.Context, raw string, limit int64) ([]byte, error) {
	return FetchSource(ctx, raw, limit, "")
}

// Catalog-directed spec fetches may reuse only the original source origin's
// binding. A fetched document cannot select another host's local credentials.
func FetchSource(ctx context.Context, raw string, limit int64, source string) ([]byte, error) {
	if e := RemoteURL(raw); e != nil {
		return nil, e
	}
	var transport http.RoundTripper = Transport()
	if source != "" {
		if e := CatalogDestination(raw, source); e != nil {
			return nil, e
		}
		transport = CatalogTransport(source)
		origin, _ := SourceOrigin(raw)
		original, _ := SourceOrigin(source)
		if origin != original {
			ctx = context.WithValue(ctx, sourceAccessKey{}, (*SourceAccess)(nil))
		}
	}
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("source redirect refused") }}
	defer client.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if e := sourceAuthentication(ctx, raw, req); e != nil {
		return nil, e
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, errors.New("source download failed; check URL, proxy and network")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, &SourceHTTPError{Status: resp.StatusCode}
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, errors.New("source read failed or exceeds byte limit")
	}
	return b, nil
}

// SourceHTTPError exposes only status for safe protocol detection, never a response body.
type SourceHTTPError struct{ Status int }

func (e *SourceHTTPError) Error() string { return "source did not return HTTP 200" }
