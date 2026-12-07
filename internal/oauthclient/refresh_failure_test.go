package oauthclient

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestRefreshFailureKeepsTransientErrorsSeparateFromLostConsent(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		want   string
	}{
		{400, "invalid_grant", "AUTH_REQUIRED"},
		{401, "invalid_client", "OAUTH_FAILED"},
		{429, "", "OAUTH_UNAVAILABLE"},
		{502, "", "OAUTH_UNAVAILABLE"},
		{400, "temporarily_unavailable", "OAUTH_UNAVAILABLE"},
	} {
		err := classifyRefreshFailure(&oauth2.RetrieveError{
			Response:         &http.Response{StatusCode: tc.status},
			ErrorCode:        tc.code,
			ErrorDescription: "secret-response-body",
		})
		requireCode(t, err, tc.want)
		if strings.Contains(err.Error(), "secret-response-body") {
			t.Fatal("token endpoint response was exposed")
		}
	}
	requireCode(t, classifyRefreshFailure(errors.New("network failure")), "OAUTH_UNAVAILABLE")
}
