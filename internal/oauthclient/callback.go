package oauthclient

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

type Callback struct {
	URL     string
	server  *http.Server
	mu      sync.Mutex
	state   string
	results chan *AuthorizationResult
	denied  chan struct{}
}

// NewCallback accepts only literal loopback IPs. Port zero picks an ephemeral
// port for DCR; pre-registered clients should configure a fixed redirect URL.
func NewCallback(raw string) (*Callback, error) {
	if raw == "" {
		raw = "http://127.0.0.1:0/oauth/callback"
	}
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || u.Path == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fault("CONFIG_ERROR", "OAuth callback must use an HTTP loopback IP and port", "Configure oauth.redirect_url, for example http://127.0.0.1:7332/oauth/callback.")
	}
	l, e := net.Listen("tcp", u.Host)
	if e != nil {
		return nil, failed(nil, "could not listen for local OAuth callback")
	}
	u.Host = l.Addr().String()
	r := &Callback{URL: u.String(), results: make(chan *AuthorizationResult, 1), denied: make(chan struct{}, 1)}
	r.server = &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		if req.Method != "GET" || req.Host != u.Host || req.URL.Path != u.Path || req.Header.Get("Origin") != "" {
			http.Error(w, "Invalid callback", 400)
			return
		}
		q, e := url.ParseQuery(req.URL.RawQuery)
		if e != nil || len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["iss"]) > 1 || len(q["error"]) > 1 {
			http.Error(w, "Invalid callback", 400)
			return
		}
		r.mu.Lock()
		state := r.state
		r.mu.Unlock()
		if state == "" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "Invalid state", 400)
			return
		}
		if q.Get("error") != "" {
			select {
			case r.denied <- struct{}{}:
			default:
			}
			http.Error(w, "Authorization denied. Return to your terminal.", 400)
			return
		}
		if q.Get("code") == "" {
			http.Error(w, "Missing authorization code", 400)
			return
		}
		select {
		case r.results <- &AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}:
		default:
		}
		fmt.Fprint(w, "Authorization response received. Check your terminal for the login result; you may close this tab.")
	})}
	go func() { _ = r.server.Serve(l) }()
	return r, nil
}
func (r *Callback) Close() { _ = r.server.Close() }
func (r *Callback) Fetch(notify func(string) error) FetchCode {
	return func(ctx context.Context, raw string) (*AuthorizationResult, error) {
		u, e := url.Parse(raw)
		if e != nil || u.Query().Get("state") == "" {
			return nil, errors.New("invalid authorization URL")
		}
		r.mu.Lock()
		r.state = u.Query().Get("state")
		r.mu.Unlock()
		if e = notify(raw); e != nil {
			return nil, e
		}
		select {
		case result := <-r.results:
			return result, nil
		case <-r.denied:
			return nil, errors.New("authorization denied")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
