package resultstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func testStore(t *testing.T, dir, profile string, now *time.Time, quota int64) *Store {
	t.Helper()
	s, e := New(Options{Dir: dir, Profile: profile, TTL: time.Hour, Quota: quota, MaxBytes: 1 << 20, Now: func() time.Time { return *now }})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func TestStoreRoundTripProfilesExpiryQuotaAndCorruption(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	dir := t.TempDir()
	a := testStore(t, dir, "id-a", &now, 1200)
	b := testStore(t, dir, "id-b", &now, 1200)
	raw := []byte(`{"ok":false,"code":"TOOL_ERROR","error":"number must be string","data":{"secret":"explicit-user-result","value":42}}`)
	m, e := a.Put(ctx, raw)
	if e != nil {
		t.Fatal(e)
	}
	got, e := a.Get(ctx, m.Ref)
	if e != nil || string(got) != string(raw) {
		t.Fatal(string(got), e)
	}
	if _, e = b.Get(ctx, m.Ref); !errors.Is(e, ErrNotFound) {
		t.Fatal("cross-profile access", e)
	}
	list, e := a.List(ctx)
	if e != nil || len(list.Items) != 1 || list.Items[0].Ref != m.Ref {
		t.Fatal(list, e)
	}
	for _, ref := range []string{"../../outside", m.Ref + "/../secret", "file://secret", "result_ABC"} {
		if _, e = a.Get(ctx, ref); !errors.Is(e, ErrNotFound) {
			t.Fatal("unsafe ref", e)
		}
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(a.dir)
		if info.Mode().Perm() != 0700 {
			t.Fatal(info.Mode())
		}
		info, _ = os.Stat(filepath.Join(a.dir, m.Ref+".json"))
		if info.Mode().Perm() != 0600 {
			t.Fatal(info.Mode())
		}
	}
	large := []byte(`{"ok":true,"data":"` + strings.Repeat("x", 800) + `"}`)
	if _, e = a.Put(ctx, large); !errors.Is(e, ErrQuota) {
		t.Fatal("quota bypass", e)
	}
	now = now.Add(2 * time.Hour)
	if _, e = a.Get(ctx, m.Ref); !errors.Is(e, ErrNotFound) {
		t.Fatal("expired result returned", e)
	}
	if _, e = a.Put(ctx, large); e != nil {
		t.Fatal("expired entry quota not reclaimed", e)
	}
	c := testStore(t, t.TempDir(), "a", &now, 1<<20)
	m, e = c.Put(ctx, raw)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(c.dir, m.Ref+".json")
	saved, _ := os.ReadFile(path)
	saved[len(saved)-2] = '0'
	if e = os.WriteFile(path, saved, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = c.Get(ctx, m.Ref); !errors.Is(e, ErrCorrupt) {
		t.Fatal("corrupt payload accepted", e)
	}
	if e = os.WriteFile(path, []byte("secret-invalid-metadata"), 0600); e != nil {
		t.Fatal(e)
	}
	list, e = c.List(ctx)
	if e != nil || len(list.CorruptRefs) != 1 || list.CorruptRefs[0] != m.Ref {
		t.Fatal(list, e)
	}
	if e = c.Delete(ctx, m.Ref); e != nil {
		t.Fatal(e)
	}
}
func TestStoreConcurrentWritersAndSmallerReadLimit(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	s := testStore(t, dir, "same", &now, 1<<20)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := s.Put(ctx, []byte(`{"ok":true,"data":{"n":1}}`)); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	list, e := s.List(ctx)
	if e != nil || len(list.Items) != 20 {
		t.Fatal(len(list.Items), e)
	}
	raw := []byte(`{"ok":true,"data":"` + strings.Repeat("x", 1000) + `"}`)
	m, e := s.Put(ctx, raw)
	if e != nil {
		t.Fatal(e)
	}
	small, e := New(Options{Dir: dir, Profile: "same", TTL: time.Hour, Quota: 1 << 20, MaxBytes: 64})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = small.Get(ctx, m.Ref); !errors.Is(e, ErrTooLarge) {
		t.Fatal("oversize read not bounded", e)
	}
	list, e = small.List(ctx)
	if e != nil || len(list.Items) != 21 || len(list.CorruptRefs) != 0 {
		t.Fatal("listing loaded oversized payload", list, e)
	}
}
