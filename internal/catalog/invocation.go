package catalog

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
)

// InvocationOptions are local caller inputs, never downloaded from a skill.
// Approval tokens are issued and validated by the external gateway.
type InvocationOptions struct{ ID, ApprovalToken string }

var invocationID = regexp.MustCompile(`^inv_[a-f0-9]{32}$`)
var approvalID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func ValidInvocationID(s string) bool { return invocationID.MatchString(s) }

// InvokeDetailed sends once. A stable ID alone does not guarantee deduplication.
// Only a matching gateway acknowledgement reports recorded/replayed status.
func (c *Client) InvokeDetailed(ctx context.Context, id, operation, revision string, args map[string]any, o InvocationOptions) (any, error) {
	if o.ID == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, fault("INTERNAL_ERROR", "cannot create invocation ID", "No invocation was sent.")
		}
		o.ID = "inv_" + hex.EncodeToString(b[:])
	}
	if !ValidInvocationID(o.ID) || (o.ApprovalToken != "" && !validText(o.ApprovalToken, 64<<10)) {
		return nil, fault("INVALID_ARGUMENT", "invalid invocation ID or approval credential", "Use inv_ followed by32 lowercase hexadecimal digits and a single-line approval token.")
	}
	if c.containsSecret(o.ID) || (o.ApprovalToken != "" && strings.Contains(o.ID, o.ApprovalToken)) {
		return nil, fault("INVALID_ARGUMENT", "invocation ID cannot contain credential material", "Choose a nonsecret invocation ID.")
	}
	meta := map[string]any{"invocation_id": o.ID, "deduplication": "not_confirmed", "invocation_attempted": false}
	local := *c
	local.secrets = []string{c.token, o.ApprovalToken}
	dispatched := false
	local.dispatched = &dispatched
	invalidAck := false
	local.observe = func(resp *http.Response) {
		meta["http_status"] = resp.StatusCode
		if sec, ok := retryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
			meta["retry_after_seconds"] = sec
		}
		if v := resp.Header.Get("X-Skill-Approval-Request-ID"); approvalID.MatchString(v) && !local.containsSecret(v) {
			meta["approval_request_id"] = v
		}
		ack, dedup := resp.Header.Get("X-Skill-Invocation-ID"), resp.Header.Get("X-Skill-Deduplication")
		if ack != "" || dedup != "" {
			if len(resp.Header.Values("X-Skill-Invocation-ID")) != 1 || len(resp.Header.Values("X-Skill-Deduplication")) != 1 || ack != o.ID || (dedup != "recorded" && dedup != "replayed") {
				invalidAck = true
				return
			}
			meta["deduplication"] = dedup
		}
	}
	headers := http.Header{"X-Skill-Invocation-ID": {o.ID}}
	if o.ApprovalToken != "" {
		headers.Set("X-Skill-Approval-Token", o.ApprovalToken)
	}
	value, err := local.invoke(ctx, id, operation, revision, args, headers)
	meta["invocation_attempted"] = dispatched
	if invalidAck {
		err = invalidResponse()
		meta["deduplication"] = "not_confirmed"
	}
	return capability.WithMetadata{Data: value, Meta: map[string]any{"gateway": meta}}, err
}
func retryAfter(s string, now time.Time) (int64, bool) {
	if len(s) == 0 || len(s) > 128 {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		at, e := http.ParseTime(s)
		if e != nil {
			return 0, false
		}
		n = int64(at.Sub(now).Seconds())
		if at.After(now) && n == 0 {
			n = 1
		}
	}
	if n < 0 || n > 86400 {
		return 0, false
	}
	return n, true
}
func (c *Client) containsSecret(s string) bool {
	if c.token != "" && strings.Contains(s, c.token) {
		return true
	}
	for _, secret := range c.secrets {
		if secret != "" && strings.Contains(s, secret) {
			return true
		}
	}
	return false
}
func (c *Client) redactString(s string) string {
	if c.token != "" {
		s = strings.ReplaceAll(s, c.token, "[REDACTED]")
	}
	for _, secret := range c.secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[REDACTED]")
		}
	}
	return s
}

// GetWithSecrets revalidates metadata in the same invocation secret scope.
// Secrets are never sent on GET; reflected values are rejected before caching.
func (c *Client) GetWithSecrets(ctx context.Context, id string, secrets ...string) (Skill, error) {
	local := *c
	local.secrets = append(append([]string(nil), c.secrets...), secrets...)
	local.observe = nil
	local.dispatched = nil
	return local.Get(ctx, id)
}
func (c *Client) containsJSONSecret(value any) bool {
	raw, err := json.Marshal(value)
	if err != nil {
		return true
	}
	secrets := append([]string{c.token}, c.secrets...)
	for _, s := range secrets {
		if s == "" {
			continue
		}
		quoted, _ := json.Marshal(s)
		if bytes.Contains(raw, quoted[1:len(quoted)-1]) {
			return true
		}
	}
	return false
}
