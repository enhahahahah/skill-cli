package oauthclient

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func policyCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(123), Subject: pkix.Name{CommonName: "synthetic enterprise CA"}, DNSNames: []string{"issuer.test", "proxy.test"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true}
	raw, e := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	priv, _ := x509.MarshalECPrivateKey(key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
	pair, e := tls.X509KeyPair(certPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: priv}))
	if e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(t.TempDir(), "local-ca.pem")
	if e = os.WriteFile(file, certPEM, 0600); e != nil {
		t.Fatal(e)
	}
	return pair, file
}
func policyDNS(t *testing.T) {
	t.Helper()
	server, e := net.ListenPacket("udp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 2048)
		for {
			n, address, e := server.ReadFrom(buf)
			if e != nil {
				return
			}
			packet := append([]byte(nil), buf[:n]...)
			if n < 16 {
				continue
			}
			end := 12
			for end < len(packet) && packet[end] != 0 {
				end += int(packet[end]) + 1
			}
			end++
			if end+4 > len(packet) {
				continue
			}
			typ := binary.BigEndian.Uint16(packet[end : end+2])
			reply := append([]byte(nil), packet[:end+4]...)
			binary.BigEndian.PutUint16(reply[2:4], 0x8180)
			binary.BigEndian.PutUint16(reply[6:8], 0)
			binary.BigEndian.PutUint16(reply[8:10], 0)
			binary.BigEndian.PutUint16(reply[10:12], 0)
			if typ == 1 {
				binary.BigEndian.PutUint16(reply[6:8], 1)
				reply = append(reply, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4, 127, 0, 0, 1)
			}
			server.WriteTo(reply, address)
		}
	}()
	previous := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", server.LocalAddr().String())
	}}
	t.Cleanup(func() { net.DefaultResolver = previous; server.Close(); <-done })
}
func TestOAuthNetworkPolicyTLSAndPinnedCONNECT(t *testing.T) {
	policyDNS(t)
	certificate, ca := policyCertificate(t)
	var received atomic.Int32
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.TLS.ServerName != "issuer.test" || !strings.HasPrefix(r.Host, "issuer.test:") {
			t.Errorf("inner TLS SNI/Host lost: %q %q", r.TLS.ServerName, r.Host)
		}
		io.WriteString(w, `{}`)
	}))
	target.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	target.StartTLS()
	defer target.Close()
	targetURL, _ := url.Parse(target.URL)
	origin := "https://issuer.test:" + targetURL.Port()
	for _, outerTLS := range []bool{false, true} {
		for _, proxyDNS := range []bool{false, true} {
			t.Run(strings.Join([]string{map[bool]string{false: "http", true: "https"}[outerTLS], map[bool]string{false: "pinned", true: "delegated"}[proxyDNS]}, "-"), func(t *testing.T) {
				var connects atomic.Int32
				proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					connects.Add(1)
					want := "127.0.0.1:" + targetURL.Port()
					if proxyDNS {
						want = "issuer.test:" + targetURL.Port()
					}
					if r.Method != "CONNECT" || r.Host != want || r.Header.Get("Authorization") != "" {
						t.Errorf("unexpected CONNECT %s %q", r.Method, r.Host)
					}
					if outerTLS && r.TLS.ServerName != "proxy.test" {
						t.Error("outer TLS SNI lost")
					}
					upstream, e := net.DialTimeout("tcp", r.Host, time.Second)
					if e != nil {
						w.WriteHeader(502)
						return
					}
					client, _, e := w.(http.Hijacker).Hijack()
					if e != nil {
						upstream.Close()
						return
					}
					client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
					go func() { defer client.Close(); defer upstream.Close(); io.Copy(upstream, client) }()
					io.Copy(client, upstream)
				}))
				if outerTLS {
					proxy.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
					proxy.StartTLS()
				} else {
					proxy.Start()
				}
				defer proxy.Close()
				proxyURL, _ := url.Parse(proxy.URL)
				proxyAddress := proxyURL.Scheme + "://proxy.test:" + proxyURL.Port()
				p := &NetworkPolicy{AllowedOrigins: []string{origin}, AllowedCIDRs: []string{"127.0.0.1/32"}, CAFile: ca, Proxy: proxyAddress, ProxyDNS: proxyDNS}
				h, e := newPolicyHTTPClient(origin+"/mcp", p)
				if e != nil {
					t.Fatal(e)
				}
				defer h.CloseIdleConnections()
				request, _ := http.NewRequest("GET", origin+"/metadata", nil)
				request.Header.Set("Authorization", "Bearer synthetic-secret")
				response, e := h.Do(request)
				if e != nil {
					t.Fatal(e)
				}
				io.Copy(io.Discard, response.Body)
				response.Body.Close()
				if connects.Load() != 1 {
					t.Fatal(connects.Load())
				}
				before := connects.Load()
				if _, e = h.Get("https://unlisted.test/token"); e == nil || connects.Load() != before {
					t.Fatal("unlisted origin reached proxy", e)
				}
			})
		}
	}
	if received.Load() != 4 {
		t.Fatal(received.Load())
	}
	// A custom CA is required; policy never disables TLS verification.
	p := &NetworkPolicy{AllowedOrigins: []string{origin}, AllowedCIDRs: []string{"127.0.0.1/32"}}
	h, e := newPolicyHTTPClient(origin+"/mcp", p)
	if e != nil {
		t.Fatal(e)
	}
	defer h.CloseIdleConnections()
	if _, e = h.Get(origin); e == nil {
		t.Fatal("untrusted private CA accepted")
	}
}
func TestOAuthNetworkPolicyCannotPermitMetadataOrReservedIPs(t *testing.T) {
	p := &NetworkPolicy{AllowedCIDRs: []string{"0.0.0.0/0", "::/0"}}
	for _, raw := range []string{"169.254.169.254", "169.254.170.2", "168.63.129.16", "100.100.100.200", "192.0.0.192", "fd00:ec2::254", "fe80::1", "127.0.0.1"} {
		allowed := p.permitsIP(net.ParseIP(raw), false)
		if raw == "127.0.0.1" {
			if !allowed {
				t.Fatal("explicit private CIDR ignored")
			}
		} else if allowed {
			t.Fatal("metadata/linklocal escaped policy", raw)
		}
	}
	p.AllowedOrigins = []string{"https://metadata.google.internal"}
	p.Proxy = "http://127.0.0.1:8080"
	p.ProxyDNS = true
	if e := p.checkEndpoint("https://metadata.google.internal/token", false); e == nil {
		t.Fatal("known metadata host allowed through delegated proxy")
	}
	p.AllowedOrigins = []string{"https://169.254.169.254"}
	if e := p.checkEndpoint("https://169.254.169.254/token", false); e == nil {
		t.Fatal("literal metadata escaped delegated proxy")
	}
	p.AllowedOrigins = []string{"https://login.example.com"}
	if e := p.checkEndpoint("https://login.example.com:8443/token", false); e == nil {
		t.Fatal("origin port widened")
	}
}
func TestOAuthNetworkPolicyIsSessionBoundAndCloned(t *testing.T) {
	cfg := Config{Network: &NetworkPolicy{AllowedOrigins: []string{"https://example.com"}}}
	m, e := New("https://example.com/mcp", "profile", cfg, &memoryStore{values: map[string]string{}})
	if e != nil {
		t.Fatal(e)
	}
	cfg.Network.AllowedOrigins[0] = "https://attacker.example"
	if e = m.cfg.Network.checkEndpoint("https://attacker.example/token", false); e == nil {
		t.Fatal("network policy mutated through caller alias")
	}
	changed := m.cfg
	clone := *changed.Network
	changed.Network = &clone
	changed.Network.Proxy = "http://proxy.example:3128"
	if sessionKey(m.resource, "profile", changed) == m.key {
		t.Fatal("network policy not bound to session")
	}
}

func TestPrivateOAuthDeviceRefreshAndRevokeThroughProxy(t *testing.T) {
	policyDNS(t)
	certificate, ca := policyCertificate(t)
	origin := ""
	var tokenCalls, revokeCalls, connects atomic.Int32
	issuer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+origin+`/resource"`)
			w.WriteHeader(401)
		case "/resource":
			fmt.Fprintf(w, `{"resource":%q,"authorization_servers":[%q]}`, origin+"/mcp", origin)
		case "/.well-known/oauth-authorization-server":
			fmt.Fprintf(w, `{"issuer":%q,"token_endpoint":%q,"device_authorization_endpoint":%q,"revocation_endpoint":%q}`, origin, origin+"/token", origin+"/device", origin+"/revoke")
		case "/device":
			fmt.Fprintf(w, `{"device_code":"private-device-secret","user_code":"ABCD","verification_uri":%q,"expires_in":30,"interval":1}`, origin+"/verify")
		case "/token":
			tokenCalls.Add(1)
			r.ParseForm()
			if r.Form.Get("resource") != origin+"/mcp" {
				t.Error("resource binding lost through CONNECT")
			}
			io.WriteString(w, `{"access_token":"private-access","refresh_token":"private-refresh","token_type":"Bearer","expires_in":3600}`)
		case "/revoke":
			revokeCalls.Add(1)
			r.ParseForm()
			if r.Form.Get("token") == "" {
				t.Error("empty revoke token")
			}
			io.WriteString(w, `{}`)
		default:
			w.WriteHeader(404)
		}
	}))
	issuer.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	issuer.StartTLS()
	defer issuer.Close()
	u, _ := url.Parse(issuer.URL)
	origin = "https://issuer.test:" + u.Port()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connects.Add(1)
		if r.Method != "CONNECT" || r.Host != "127.0.0.1:"+u.Port() {
			t.Error("proxy did not receive checked IP")
		}
		upstream, e := net.Dial("tcp", r.Host)
		if e != nil {
			w.WriteHeader(502)
			return
		}
		client, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			upstream.Close()
			return
		}
		client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		go func() { defer client.Close(); defer upstream.Close(); io.Copy(upstream, client) }()
		io.Copy(client, upstream)
	}))
	defer proxy.Close()
	m, e := New(origin+"/mcp", "private-proxy", Config{ClientID: "private-client", RedirectURL: "http://127.0.0.1:9981/callback", Network: &NetworkPolicy{AllowedOrigins: []string{origin}, AllowedCIDRs: []string{"127.0.0.1/32"}, CAFile: ca, Proxy: proxy.URL}}, &memoryStore{values: map[string]string{}})
	if e != nil {
		t.Fatal(e)
	}
	m.lockDir = t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if e = m.LoginDevice(ctx, func(uri, code string) error {
		if uri != origin+"/verify" || code != "ABCD" {
			t.Fatal("bad consent")
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	session, e := m.load()
	if e != nil {
		t.Fatal(e)
	}
	session.Token.Expiry = time.Now().Add(-time.Hour)
	m.save(session)
	if token, e := m.Token(ctx); e != nil || token != "private-access" {
		t.Fatal(token, e)
	}
	if e = m.RevokeLogout(ctx); e != nil {
		t.Fatal(e)
	}
	if tokenCalls.Load() != 2 || revokeCalls.Load() != 2 || connects.Load() < 3 {
		t.Fatal(tokenCalls.Load(), revokeCalls.Load(), connects.Load())
	}
}

func TestOAuthProxyCONNECTCancellationAndHeaderLimit(t *testing.T) {
	for _, mode := range []string{"cancel", "oversize"} {
		t.Run(mode, func(t *testing.T) {
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "cancel" {
					<-r.Context().Done()
					return
				}
				connection, _, e := w.(http.Hijacker).Hijack()
				if e != nil {
					return
				}
				defer connection.Close()
				connection.Write([]byte("HTTP/1.1 200 Connection Established\r\nX-Fill: " + strings.Repeat("x", 40<<10) + "\r\n\r\n"))
			}))
			defer proxy.Close()
			p := &NetworkPolicy{AllowedOrigins: []string{"https://example.com"}, AllowedCIDRs: []string{"127.0.0.1/32"}, Proxy: proxy.URL, ProxyDNS: true}
			h, e := newPolicyHTTPClient("https://example.com/mcp", p)
			if e != nil {
				t.Fatal(e)
			}
			defer h.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			request, _ := http.NewRequestWithContext(ctx, "GET", "https://example.com/token", nil)
			start := time.Now()
			if _, e = h.Do(request); e == nil || time.Since(start) > time.Second {
				t.Fatal("CONNECT did not fail within bounds", e, time.Since(start))
			}
		})
	}
}
