package hostutil

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"unicode"

	"github.com/wolvever/skill-cli/internal/credentials"
)

// SourceBinding contains references only; fetched documents never populate it.
type SourceBinding struct {
	Header  string `json:"header"`
	Keyring string `json:"keyring,omitempty"`
	Env     string `json:"env,omitempty"`
}

type SourceAccess struct {
	bindings map[string]SourceBinding
	store    credentials.Store
}
type sourceAccessKey struct{}

func SourceOrigin(raw string) (string, error) {
	if err := RemoteURL(raw); err != nil {
		return "", err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("invalid source URL")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && !((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
		host += ":" + port
	}
	return strings.ToLower(u.Scheme) + "://" + host, nil
}
func ValidateSourceBinding(origin string, b SourceBinding) error {
	u, err := url.Parse(origin)
	if _, e := SourceOrigin(origin); err != nil || e != nil || u == nil || (u.Path != "" && u.Path != "/") {
		return errors.New("source binding requires an HTTP(S) origin without path, query or credentials")
	}
	if (b.Keyring == "") == (b.Env == "") || (b.Keyring != "" && !credentials.ValidName(b.Keyring)) || (b.Env != "" && !credentials.ValidEnv(b.Env)) {
		return errors.New("source binding requires exactly one keyring or environment reference")
	}
	if b.Header == "" {
		return errors.New("source header is required")
	}
	for _, c := range b.Header {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return errors.New("invalid source header")
		}
	}
	switch strings.ToLower(b.Header) {
	case "host", "cookie", "proxy-authorization", "content-length", "transfer-encoding", "connection", "proxy-connection", "upgrade", "te", "trailer":
		return errors.New("source authentication cannot override routing, cookie or connection headers")
	}
	return nil
}
func NewSourceAccess(bindings map[string]SourceBinding, store credentials.Store) (*SourceAccess, error) {
	if len(bindings) > 128 {
		return nil, errors.New("at most 128 source bindings are supported")
	}
	a := &SourceAccess{bindings: map[string]SourceBinding{}, store: store}
	if a.store == nil {
		a.store = credentials.DefaultStore()
	}
	for origin, b := range bindings {
		if err := ValidateSourceBinding(origin, b); err != nil {
			return nil, err
		}
		key, _ := SourceOrigin(origin)
		if _, exists := a.bindings[key]; exists {
			return nil, errors.New("duplicate source origin")
		}
		a.bindings[key] = b
	}
	return a, nil
}
func WithSourceAccess(ctx context.Context, access *SourceAccess) context.Context {
	if access == nil {
		return ctx
	}
	return context.WithValue(ctx, sourceAccessKey{}, access)
}
func SourceAccessFromContext(ctx context.Context) *SourceAccess {
	a, _ := ctx.Value(sourceAccessKey{}).(*SourceAccess)
	return a
}
func HasSourceBinding(ctx context.Context, raw string) bool {
	a := SourceAccessFromContext(ctx)
	if a == nil {
		return false
	}
	origin, e := SourceOrigin(raw)
	if e != nil {
		return false
	}
	_, ok := a.bindings[origin]
	return ok
}
func sourceAuthentication(ctx context.Context, raw string, request *http.Request) error {
	a := SourceAccessFromContext(ctx)
	if a == nil {
		return nil
	}
	origin, err := SourceOrigin(raw)
	if err != nil {
		return err
	}
	b, ok := a.bindings[origin]
	if !ok {
		return nil
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	var value string
	if b.Env != "" {
		value = os.Getenv(b.Env)
	} else {
		value, err = a.store.Get(b.Keyring)
	}
	if err == nil {
		value, err = credentials.Normalize(value)
	}
	if err != nil || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return &credentials.Error{Code: "AUTH_FAILED", Message: "source credential is unavailable or invalid", Hint: "Check the trusted local source binding and credential store; no request was sent."}
	}
	if strings.EqualFold(b.Header, "Authorization") {
		value = "Bearer " + value
	}
	request.Header.Set(b.Header, value)
	return nil
}
