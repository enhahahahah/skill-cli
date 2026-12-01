package resultstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewAbandonedStagingConsumesPhysicalQuota(t *testing.T) {
	now := time.Now()
	s := testStore(t, t.TempDir(), "profile-id", &now, 768)
	ctx := context.Background()
	if err := s.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.dir, ".skill-cli-result-orphan")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 1024)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Probe(ctx); !errors.Is(err, ErrQuota) {
		t.Fatal("abandoned staging not counted before invocation", err)
	}
	if _, err := s.Put(ctx, []byte(`{"ok":true,"data":1}`)); !errors.Is(err, ErrQuota) {
		t.Fatal("orphan bypassed physical quota", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := s.Probe(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestReviewOpaqueReferencesCannotEscapeOrCrossProfiles(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	a := testStore(t, dir, "immutable-id-A", &now, 1<<20)
	b := testStore(t, dir, "immutable-id-B", &now, 1<<20)
	ctx := context.Background()
	original := []byte(`{"ok":false,"code":"TOOL_ERROR","error":"retain this","hint":"no replay","data":{"n":9007199254740993}}`)
	m, err := a.Put(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Get(ctx, m.Ref); !errors.Is(err, ErrNotFound) {
		t.Fatal("crossprofile ref resolved", err)
	}
	if err := b.Delete(ctx, m.Ref); !errors.Is(err, ErrNotFound) {
		t.Fatal("crossprofile ref deleted", err)
	}
	for _, ref := range []string{"../" + m.Ref, "/absolute", m.Ref + ".json", strings.ToUpper(m.Ref), "result_" + strings.Repeat("0", 10000)} {
		if _, err := a.Get(ctx, ref); !errors.Is(err, ErrNotFound) {
			t.Fatal("nonopaque ref accepted", err)
		}
	}
	got, err := a.Get(ctx, m.Ref)
	if err != nil || string(got) != string(original) {
		t.Fatal("original error/number changed", string(got), err)
	}
	now = now.Add(time.Hour + time.Second)
	if _, err := a.Get(ctx, m.Ref); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired result returned", err)
	}
	if _, err := os.Stat(filepath.Join(a.dir, m.Ref+".json")); !os.IsNotExist(err) {
		t.Fatal("expired result did not release storage", err)
	}
}
