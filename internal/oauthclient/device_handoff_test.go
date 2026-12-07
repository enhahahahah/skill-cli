package oauthclient

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/credentials"
)

func TestDeviceHandoffResumesAcrossManagersAndHonorsPolling(t *testing.T) {
	fixture := newExtensionFixture(t, "client_secret_post")
	first, store := extensionManager(t, fixture)
	ctx := context.Background()
	begin, err := first.BeginDeviceHandoff(ctx)
	if err != nil || begin.Status != "user_action_required" || begin.UserCode != "ABCD-EFGH" || begin.PollAfterSeconds != 1 {
		t.Fatalf("begin = %+v, %v", begin, err)
	}
	public, err := json.Marshal(begin)
	if err != nil || strings.Contains(string(public), "hidden-device-code") || strings.Contains(string(public), "client-secret-1") {
		t.Fatal("handoff output includes private credentials")
	}
	next, err := New(first.resource, "extension", first.cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	next.lockDir = first.lockDir
	repeat, err := next.BeginDeviceHandoff(ctx)
	if err != nil || repeat.ID != begin.ID {
		t.Fatalf("repeat = %+v, %v", repeat, err)
	}
	early, err := next.CheckDeviceHandoff(ctx, begin.ID)
	if err != nil || early.Status != "pending" || early.UserCode != "" || fixture.polls.Load() != 0 {
		t.Fatalf("early = %+v, %v", early, err)
	}
	unlock, err := first.lock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	busyCtx, cancel := context.WithTimeout(ctx, time.Second)
	_, err = next.CheckDeviceHandoff(busyCtx, begin.ID)
	cancel()
	unlock()
	var busy *credentials.Error
	if !errors.As(err, &busy) || busy.Code != "AUTH_FLOW_BUSY" || fixture.polls.Load() != 0 {
		t.Fatalf("busy = %v, polls = %d", err, fixture.polls.Load())
	}
	fixture.secret.Store("rotated-secret")
	if err = store.Set("test-client-secret", "rotated-secret"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"pending", "pending", "authorized"} {
		flow, err := next.loadDevice()
		if err != nil || flow.Client.ClientSecret != "" {
			t.Fatalf("invalid stored client: %v", err)
		}
		flow.Next = time.Now().Add(-time.Second)
		if err := next.saveSecure(next.deviceKey(), flow); err != nil {
			t.Fatal(err)
		}
		result, err := next.CheckDeviceHandoff(ctx, begin.ID)
		if err != nil || result.Status != want || fixture.polls.Load() != int32(i+1) {
			t.Fatalf("poll %d = %+v, %v", i, result, err)
		}
		if i == 1 && result.PollAfterSeconds != 6 {
			t.Fatalf("slow_down interval = %d", result.PollAfterSeconds)
		}
	}
	if token, err := first.Token(ctx); err != nil || token != "new-access" {
		t.Fatalf("shared session unavailable: %v", err)
	}
	terminal, err := next.loadDevice()
	if err != nil || terminal.Code != "" {
		t.Fatal("terminal record still contains device code")
	}
	if err := next.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := first.CheckDeviceHandoff(ctx, begin.ID); err == nil {
		t.Fatal("logout left an active flow")
	}
}
