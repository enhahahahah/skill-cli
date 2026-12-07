package oauthclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

// DeviceHandoff contains only the public parts of a device authorization flow.
type DeviceHandoff struct {
	ID               string    `json:"flow_id"`
	Status           string    `json:"status"`
	URI              string    `json:"verification_uri,omitempty"`
	URIComplete      string    `json:"verification_uri_complete,omitempty"`
	UserCode         string    `json:"user_code,omitempty"`
	ExpiresAt        time.Time `json:"expires_at"`
	PollAfterSeconds int64     `json:"poll_after_seconds,omitempty"`
}

type deviceFlow struct {
	DeviceHandoff
	Code             string
	Resource, Issuer string
	Client           oauth2.Config
	Next             time.Time
	Interval         int64
}

func safeDeviceURI(raw, code string) bool {
	decoded, err := url.QueryUnescape(raw)
	return err == nil && len(raw) <= 8192 && !strings.Contains(raw, code) && !strings.Contains(decoded, code)
}

func sameDeviceOrigin(a, b string) bool {
	base, e := url.Parse(a)
	other, err := url.Parse(b)
	return e == nil && err == nil && base.Scheme == other.Scheme && strings.EqualFold(base.Host, other.Host)
}

func (m *Manager) deviceKey() string { return m.key + ".device" }

func (m *Manager) loadDevice() (*deviceFlow, error) {
	raw, err := m.loadSecure(m.deviceKey())
	if err != nil {
		return nil, err
	}
	var flow deviceFlow
	if json.Unmarshal(raw, &flow) != nil || !validDeviceID(flow.ID) || flow.ExpiresAt.IsZero() {
		return nil, corrupt()
	}
	switch flow.Status {
	case "authorized", "denied", "expired", "failed":
	case "pending":
		if flow.Code == "" || flow.Issuer == "" || flow.Resource == "" || flow.Client.ClientID != m.cfg.ClientID ||
			flow.Client.ClientSecret != "" || flow.Interval < 1 || flow.Interval > 86400 || flow.Next.IsZero() ||
			secureURL(flow.Client.Endpoint.TokenURL, localResource(m.resource)) != nil {
			return nil, corrupt()
		}
	default:
		return nil, corrupt()
	}
	return &flow, nil
}

func validDeviceID(id string) bool {
	value, ok := strings.CutPrefix(id, "auth_")
	return ok && generationPattern.MatchString(value)
}

func (m *Manager) clearDevice() error {
	key := m.deviceKey()
	text, err := m.store.Get(key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	if err != nil {
		return storeError(err)
	}
	return m.deleteSecure(key, text)
}

func (flow *deviceFlow) response(showConsent bool) DeviceHandoff {
	result := flow.DeviceHandoff
	if showConsent {
		result.Status = "user_action_required"
	} else {
		result.URI, result.URIComplete, result.UserCode = "", "", ""
	}
	if flow.Status == "pending" {
		wait := time.Until(flow.Next)
		if wait > 0 {
			result.PollAfterSeconds = int64((wait + time.Second - 1) / time.Second)
		}
	}
	return result
}

func (m *Manager) BeginDeviceHandoff(ctx context.Context) (DeviceHandoff, error) {
	if m.openAPI {
		return DeviceHandoff{}, fault("OAUTH_UNSUPPORTED", "OpenAPI device handoff is unavailable", "Run auth login PROVIDER --browser.")
	}
	if m.cfg.ClientID == "" {
		return DeviceHandoff{}, fault("CONFIG_ERROR", "device handoff requires a registered client", "Configure client_id and redirect_url before starting.")
	}
	unlock, err := m.lock(ctx)
	if err != nil {
		return DeviceHandoff{}, err
	}
	defer unlock()
	existing, err := m.loadDevice()
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return DeviceHandoff{}, err
	}
	if existing != nil && existing.Status == "pending" && time.Now().Before(existing.ExpiresAt) {
		if active, e := m.load(); e == nil && active.DeviceFlowID == existing.ID {
			_, err = m.finishDevice(existing, "authorized")
			if err != nil {
				return DeviceHandoff{}, err
			}
			return existing.response(false), nil
		}
		return existing.response(true), nil
	}
	if err = m.checkStore(); err != nil {
		return DeviceHandoff{}, err
	}
	client, err := m.httpClient()
	if err != nil {
		return DeviceHandoff{}, err
	}
	defer client.CloseIdleConnections()
	_, config, flow, err := m.startDevice(ctx, client)
	if err != nil {
		return DeviceHandoff{}, err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return DeviceHandoff{}, failed(nil, "could not generate authorization flow ID")
	}
	flow.ID = "auth_" + hex.EncodeToString(nonce[:])
	flow.Status = "pending"
	config.ClientSecret = ""
	flow.Client = config
	if err = m.saveSecure(m.deviceKey(), flow); err != nil {
		return DeviceHandoff{}, err
	}
	return flow.response(true), nil
}

func (m *Manager) finishDevice(flow *deviceFlow, status string) (DeviceHandoff, error) {
	*flow = deviceFlow{DeviceHandoff: DeviceHandoff{ID: flow.ID, ExpiresAt: flow.ExpiresAt, Status: status}}
	if err := m.saveSecure(m.deviceKey(), flow); err != nil {
		return DeviceHandoff{}, err
	}
	return flow.response(false), nil
}

// CheckDeviceHandoff performs at most one token endpoint request and never waits
// for user consent. The lock also protects the session against login and logout.
func (m *Manager) CheckDeviceHandoff(ctx context.Context, id string) (DeviceHandoff, error) {
	missing := func() error {
		return fault("AUTH_FLOW_NOT_FOUND", "OAuth handoff is unavailable for this provider and profile", "Start a new auth login PROVIDER --handoff.")
	}
	if !validDeviceID(id) {
		return DeviceHandoff{}, missing()
	}
	lock, err := m.sessionLock()
	if err != nil {
		return DeviceHandoff{}, err
	}
	defer lock.Close()
	if err := ctx.Err(); err != nil {
		return DeviceHandoff{}, err
	}
	locked, err := lock.TryLock()
	if err != nil {
		return DeviceHandoff{}, failed(ctx.Err(), "could not acquire OAuth session lock")
	}
	if !locked {
		return DeviceHandoff{}, fault("AUTH_FLOW_BUSY", "another command is using this OAuth session", "Retry auth status PROVIDER --flow ID after one second.")
	}
	flow, err := m.loadDevice()
	if errors.Is(err, keyring.ErrNotFound) || err == nil && flow.ID != id {
		return DeviceHandoff{}, missing()
	}
	if err != nil {
		return DeviceHandoff{}, err
	}
	if flow.Status != "pending" {
		return flow.response(false), nil
	}
	if active, e := m.load(); e == nil && active.DeviceFlowID == id {
		return m.finishDevice(flow, "authorized")
	}
	now := time.Now()
	if !now.Before(flow.ExpiresAt) {
		return m.finishDevice(flow, "expired")
	}
	if now.Before(flow.Next) {
		return flow.response(false), nil
	}
	client, err := m.httpClient()
	if err != nil {
		return DeviceHandoff{}, err
	}
	defer client.CloseIdleConnections()
	cfg := flow.Client
	if err := m.configureClientSecret(&cfg, nil); err != nil {
		return DeviceHandoff{}, err
	}
	// Reserve the interval before sending. Another process cannot repeat a poll
	// immediately if this process exits while the request is in flight.
	flow.Next = time.Now().Add(time.Duration(flow.Interval) * time.Second)
	if err := m.saveSecure(m.deviceKey(), flow); err != nil {
		return DeviceHandoff{}, err
	}
	response, err := authFormRequest(ctx, client, cfg.Endpoint.TokenURL, cfg, url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {flow.Code},
		"resource":    {flow.Resource},
	})
	if err != nil {
		flow.Interval = min(86400, flow.Interval*2)
		if saveErr := m.delayDevice(flow); saveErr != nil {
			return DeviceHandoff{}, saveErr
		}
		return flow.response(false), failed(ctx.Err(), "device token request failed")
	}
	defer response.Body.Close()
	b, err := io.ReadAll(response.Body)
	media, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return flow.response(false), failed(ctx.Err(), "invalid device token response")
	}
	var raw struct {
		Error        string      `json:"error"`
		AccessToken  string      `json:"access_token"`
		TokenType    string      `json:"token_type"`
		RefreshToken string      `json:"refresh_token"`
		Expires      json.Number `json:"expires_in"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return flow.response(false), failed(nil, "invalid device token response")
	}
	if response.StatusCode >= 400 && response.StatusCode < 500 {
		switch raw.Error {
		case "authorization_pending", "slow_down":
			if raw.Error == "slow_down" {
				flow.Interval = min(86400, flow.Interval+5)
			}
			err := m.delayDevice(flow)
			return flow.response(false), err
		case "access_denied":
			return m.finishDevice(flow, "denied")
		case "expired_token":
			return m.finishDevice(flow, "expired")
		case "":
		default:
			return m.finishDevice(flow, "failed")
		}
	}
	if response.StatusCode != http.StatusOK || raw.Error != "" {
		return flow.response(false), failed(nil, "device token endpoint rejected the request")
	}
	token := oauth2.Token{AccessToken: raw.AccessToken, TokenType: raw.TokenType, RefreshToken: raw.RefreshToken}
	if raw.Expires != "" {
		seconds, err := raw.Expires.Int64()
		if err != nil || seconds <= 0 || seconds > 1<<31 {
			return flow.response(false), failed(nil, "invalid device access token expiry")
		}
		token.Expiry = time.Now().Add(time.Duration(seconds) * time.Second)
	}
	if err = validToken(&token); err != nil {
		return flow.response(false), err
	}
	if err = m.save(&session{DeviceFlowID: id, Version: 1, Resource: m.resource, Audience: flow.Resource, Issuer: flow.Issuer, OAuth: flow.Client, Token: token}); err != nil {
		return DeviceHandoff{}, err
	}
	return m.finishDevice(flow, "authorized")
}

func (m *Manager) delayDevice(flow *deviceFlow) error {
	flow.Next = time.Now().Add(time.Duration(flow.Interval) * time.Second)
	return m.saveSecure(m.deviceKey(), flow)
}
