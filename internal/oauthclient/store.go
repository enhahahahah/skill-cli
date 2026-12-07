package oauthclient

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/gofrs/flock"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

type session struct {
	DeviceFlowID string        `json:"device_flow_id,omitempty"`
	Version      int           `json:"version"`
	Resource     string        `json:"resource"`
	Audience     string        `json:"audience"`
	Issuer       string        `json:"issuer"`
	OAuth        oauth2.Config `json:"oauth"`
	Token        oauth2.Token  `json:"token"`
}
type manifest struct {
	Generation string `json:"generation"`
	Chunks     int    `json:"chunks"`
}

var generationPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

const chunkSize = 2000
const maxSessionBytes = 64 << 10

// Chunks stay below the portable OS keyring item limit. Publish the manifest
// last so a failed write cannot replace a usable refresh token with half JSON.
func (m *Manager) load() (*session, error) {
	data, err := m.loadSecure(m.key)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, storeError(err)
		}
		return nil, err
	}
	var s session
	if json.Unmarshal(data, &s) != nil || s.Version != 1 || s.Resource != m.resource || s.Audience == "" || s.OAuth.ClientID == "" || secureURL(s.OAuth.Endpoint.TokenURL, localResource(m.resource)) != nil {
		return nil, corrupt()
	}
	return &s, nil
}

func (m *Manager) loadSecure(key string) ([]byte, error) {
	text, err := m.store.Get(key)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, err
		}
		return nil, storeError(err)
	}
	var index manifest
	if json.Unmarshal([]byte(text), &index) != nil || !generationPattern.MatchString(index.Generation) || index.Chunks < 1 || index.Chunks > 45 {
		return nil, corrupt()
	}
	encoded := ""
	for i := 0; i < index.Chunks; i++ {
		piece, e := m.store.Get(chunkKey(key, index.Generation, i))
		if e != nil || len(piece) > chunkSize {
			return nil, corrupt()
		}
		encoded += piece
	}
	data, e := base64.StdEncoding.DecodeString(encoded)
	if e != nil || len(data) > maxSessionBytes {
		return nil, corrupt()
	}
	return data, nil
}
func chunkKey(key, generation string, i int) string {
	return fmt.Sprintf("%s.%s.%d", key, generation, i)
}
func (m *Manager) save(s *session) error {
	return m.saveSecure(m.key, s)
}

func (m *Manager) saveSecure(key string, value any) error {
	raw, e := json.Marshal(value)
	if e != nil || len(raw) > maxSessionBytes {
		return fault("OAUTH_STORE_FAILED", "OAuth data exceeds secure storage limits", "Use a provider with smaller tokens.")
	}
	var old manifest
	previous, e := m.store.Get(key)
	if e != nil && !errors.Is(e, keyring.ErrNotFound) {
		return storeError(e)
	}
	_ = json.Unmarshal([]byte(previous), &old)
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return failed(nil, "could not generate OAuth storage identifier")
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	index := manifest{hex.EncodeToString(nonce[:]), (len(encoded) + chunkSize - 1) / chunkSize}
	written := 0
	cleanup := func() {
		for i := 0; i < written; i++ {
			_ = m.store.Delete(chunkKey(key, index.Generation, i))
		}
	}
	for i := 0; i < index.Chunks; i++ {
		end := min((i+1)*chunkSize, len(encoded))
		if e = m.store.Set(chunkKey(key, index.Generation, i), encoded[i*chunkSize:end]); e != nil {
			cleanup()
			return storeError(e)
		}
		written++
	}
	root, _ := json.Marshal(index)
	if e = m.store.Set(key, string(root)); e != nil {
		cleanup()
		return storeError(e)
	}
	if generationPattern.MatchString(old.Generation) && old.Chunks <= 45 {
		for i := 0; i < old.Chunks; i++ {
			_ = m.store.Delete(chunkKey(key, old.Generation, i))
		}
	}
	return nil
}
func storeError(e error) error {
	if errors.Is(e, keyring.ErrNotFound) {
		return fault("AUTH_REQUIRED", "OAuth login is required", "Run skill-cli auth login PROVIDER on the trusted host.")
	}
	var own *credentials.Error
	if errors.As(e, &own) {
		return fault(own.Code, own.Message, own.Hint)
	}
	return fault("CREDENTIAL_STORE_UNAVAILABLE", "OAuth OS credential storage is unavailable or locked", "Unlock the OS keyring; OAuth has no plaintext storage fallback.")
}
func corrupt() error {
	return fault("OAUTH_STORE_FAILED", "stored OAuth session is invalid or incomplete", "Run auth logout PROVIDER, then auth login PROVIDER.")
}
func (m *Manager) deleteStored(text string) error {
	return m.deleteSecure(m.key, text)
}

func (m *Manager) deleteSecure(key, text string) error {
	var index manifest
	if json.Unmarshal([]byte(text), &index) != nil || !generationPattern.MatchString(index.Generation) || index.Chunks < 1 || index.Chunks > 45 {
		if e := m.store.Delete(key); e != nil {
			return storeError(e)
		}
		return nil
	}
	// Remove the manifest first, preventing any new invocation from resolving it.
	if e := m.store.Delete(key); e != nil {
		return storeError(e)
	}
	var first error
	for i := 0; i < index.Chunks; i++ {
		if e := m.store.Delete(chunkKey(key, index.Generation, i)); e != nil && !errors.Is(e, keyring.ErrNotFound) && first == nil {
			first = storeError(e)
		}
	}
	return first
}
func (m *Manager) sessionLock() (*flock.Flock, error) {
	dir := m.lockDir
	if dir == "" {
		base, e := hostutil.CacheRoot()
		if e != nil {
			return nil, failed(nil, "could not locate OAuth lock directory")
		}
		dir = filepath.Join(base, "oauth-locks")
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, failed(nil, "could not create OAuth lock directory")
	}
	return flock.New(filepath.Join(dir, m.key+".lock"), flock.SetPermissions(0600)), nil
}

func (m *Manager) lock(ctx context.Context) (func(), error) {
	l, err := m.sessionLock()
	if err != nil {
		return nil, err
	}
	ok, e := l.TryLockContext(ctx, 25*time.Millisecond)
	if e != nil || !ok {
		_ = l.Close()
		return nil, failed(ctx.Err(), "could not acquire OAuth session lock")
	}
	return func() { _ = l.Close() }, nil
}

// Manager never caches bearer tokens between HTTP requests: logout and refresh
// performed by another process are visible on the next request.
type Manager struct {
	resource, key string
	cfg           Config
	store         credentials.Store
	lockDir       string
	openAPI       bool
}

// RedirectURL returns the configured loopback callback for browser login.
func (m *Manager) RedirectURL() string { return m.cfg.RedirectURL }

// NewOpenAPI uses an explicitly trusted authorization server for a REST API.
func NewOpenAPI(resource, profile string, cfg Config, store credentials.Store) (*Manager, error) {
	if err := ValidateOpenAPI(resource, cfg); err != nil {
		return nil, err
	}
	m, err := New(resource, "openapi#"+profile, cfg, store)
	if err != nil {
		return nil, err
	}
	m.openAPI = true
	return m, nil
}

func New(resource, profile string, cfg Config, store credentials.Store) (*Manager, error) {
	if e := Validate(resource, cfg); e != nil {
		return nil, e
	}
	if store == nil {
		store = credentials.DefaultStore()
	}
	if cfg.Network != nil {
		cloned := *cfg.Network
		cloned.AllowedOrigins = append([]string(nil), cfg.Network.AllowedOrigins...)
		cloned.AllowedCIDRs = append([]string(nil), cfg.Network.AllowedCIDRs...)
		cfg.Network = &cloned
	}
	return &Manager{resource: resource, key: sessionKey(resource, profile, cfg), cfg: cfg, store: store}, nil
}
