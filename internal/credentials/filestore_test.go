package credentials

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func fileStore(t *testing.T) FileStore {
	t.Helper()
	return FileStore{Dir: filepath.Join(t.TempDir(), "settings", "secrets")}
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var own *Error
	if !errors.As(err, &own) || own.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func fileCount(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		// Replacements leave no staging file behind.
		if strings.HasPrefix(entry.Name(), ".skill-cli-") {
			t.Fatal("staging file left in the secrets directory", entry.Name())
		}
	}
	return len(entries)
}

func TestFileStoreLifecycleMatchesKeyringSemantics(t *testing.T) {
	store := fileStore(t)
	if _, err := store.Get("github"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("missing item must report not found", err)
	}
	if err := store.Delete("github"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("deleting a missing item must report not found", err)
	}
	secret := "令牌 with \"quotes\", 'apostrophes' and $dollar"
	if err := store.Set("github", secret); err != nil {
		t.Fatal(err)
	}
	if value, err := store.Get("github"); err != nil || value != secret {
		t.Fatal("round trip changed the secret", value, err)
	}
	if err := store.Set("github", "rotated"); err != nil {
		t.Fatal(err)
	}
	if value, err := store.Get("github"); err != nil || value != "rotated" || fileCount(t, store.Dir) != 1 {
		t.Fatal("rotation was not applied as a single complete file", value, err)
	}
	// A name is never used as a path fragment, and another settings root sees nothing.
	if err := store.Set("../../escape", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(store.Dir)), "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a name escaped the secrets directory")
	}
	if fileCount(t, store.Dir) != 2 {
		t.Fatal("unexpected files in the secrets directory")
	}
	other := fileStore(t)
	if _, err := other.Get("github"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("another settings root must not see the secret", err)
	}
	if err := store.Delete("github"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("github"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal(err)
	}
	if err := store.Delete("github"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestFileStoreKeepsFilesPrivateAndBounded(t *testing.T) {
	store := fileStore(t)
	if err := store.Set("github", "value"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(store.Dir)
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatal("secrets directory is not owner-only", info, err)
		}
		info, err = os.Stat(store.path("github"))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("secret file is not owner-only", info, err)
		}
		// A file that was made readable by others is replaced by a private one.
		if err = os.Chmod(store.path("github"), 0644); err != nil {
			t.Fatal(err)
		}
		if err = store.Set("github", "value"); err != nil {
			t.Fatal(err)
		}
		if info, err = os.Stat(store.path("github")); err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("replacement is not owner-only", info, err)
		}
	}
	if err := store.Set("large", strings.Repeat("x", MaxStoredBytes+1)); !errors.Is(err, keyring.ErrSetDataTooBig) {
		t.Fatal("item limit must not depend on the store", err)
	}
	// Anything that is not a regular file is refused instead of being read.
	if err := os.Mkdir(store.path("directory"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err := store.Get("directory")
	requireCode(t, err, "CREDENTIAL_STORE_UNAVAILABLE")
	// A location that cannot hold the directory fails without any keyring fallback.
	blocked := FileStore{Dir: filepath.Join(t.TempDir(), "file", "secrets")}
	if err := os.WriteFile(filepath.Dir(blocked.Dir), nil, 0600); err != nil {
		t.Fatal(err)
	}
	requireCode(t, blocked.Set("github", "value"), "CREDENTIAL_STORE_UNAVAILABLE")
}

func TestStoreSelectionEnvironmentSettingAndDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	t.Setenv(SecretStoreEnv, "")
	// The file store is the default on every platform.
	store, source := StoreSelection()
	if file, ok := store.(FileStore); !ok || file.Dir != filepath.Join(home, "secrets") || source != "default" {
		t.Fatalf("default must be the file store beside the settings: %T %v %q", store, store, source)
	}
	// A choice saved by "config secret-store" applies when the variable is not set.
	for _, choice := range []string{"keyring", "file"} {
		path := filepath.Join(home, "settings.json")
		if err := os.WriteFile(path, []byte(`{"secret_store":"`+choice+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		store, source = StoreSelection()
		if StoreName(store) != choice || source != "setting" {
			t.Fatalf("saved choice %q: %s from %q", choice, StoreName(store), source)
		}
	}
	// The environment variable has priority over the saved choice. Case and
	// surrounding spaces do not matter.
	for _, value := range []string{"KEYRING", " keyring "} {
		t.Setenv(SecretStoreEnv, value)
		if store, source = StoreSelection(); StoreName(store) != "keyring" || source != "environment" {
			t.Fatalf("%q: %s from %q", value, StoreName(store), source)
		}
	}
	t.Setenv(SecretStoreEnv, "file")
	if store, source = StoreSelection(); StoreName(store) != "file" || source != "environment" {
		t.Fatalf("file from the environment: %s from %q", StoreName(store), source)
	}
	// An unknown value fails on use and never selects a store by guess.
	t.Setenv(SecretStoreEnv, "fiel")
	store, _ = StoreSelection()
	requireCode(t, store.Set("github", "value"), "CONFIG_ERROR")
	if StoreName(store) != "unknown" {
		t.Fatal(StoreName(store))
	}
	// An unreadable or invalid settings file gives the default.
	t.Setenv(SecretStoreEnv, "")
	for _, body := range []string{`{"secret_store":"memory"}`, `{not json`} {
		if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if store, source = StoreSelection(); StoreName(store) != "file" || source != "default" {
			t.Fatalf("settings %q: %s from %q", body, StoreName(store), source)
		}
	}
	t.Setenv("SKILL_CLI_HOME", "")
	if config, err := os.UserConfigDir(); err == nil {
		if store, source = StoreSelection(); StoreName(store) != "file" || source != "default" {
			t.Fatal("the default does not follow the settings location", store, source)
		} else if file, ok := store.(FileStore); !ok || file.Dir != filepath.Join(config, "skill-cli", "secrets") {
			t.Fatal("the default store is not beside the settings", file.Dir)
		}
	}
}

func TestResolverUsesFileStoreForKeyringReferences(t *testing.T) {
	store := fileStore(t)
	resolver := New(map[string]Definition{"github": {Source: "keyring"}}, store)
	ctx := context.Background()
	if _, err := resolver.Resolve(ctx, "github"); err == nil {
		t.Fatal("a missing secret resolved")
	} else {
		requireCode(t, err, "CREDENTIAL_NOT_FOUND")
	}
	if err := resolver.Set("github", "first", false); err != nil {
		t.Fatal(err)
	}
	requireCode(t, resolver.Set("github", "second", false), "CREDENTIAL_EXISTS")
	if status := resolver.Status(ctx, "github", false); status.State != "ready" {
		t.Fatal(status)
	}
	if err := resolver.Set("github", "second", true); err != nil {
		t.Fatal(err)
	}
	if value, err := resolver.Resolve(ctx, "github"); err != nil || value != "second" {
		t.Fatal(value, err)
	}
	requireCode(t, resolver.Delete("../escape"), "INVALID_ARGUMENT")
	if err := resolver.Delete("github"); err != nil {
		t.Fatal(err)
	}
	requireCode(t, resolver.Delete("github"), "CREDENTIAL_NOT_FOUND")
	if fileCount(t, store.Dir) != 0 {
		t.Fatal("deleted secrets were not removed")
	}
	// A nil store follows SKILL_CLI_SECRET_STORE instead of assuming a keyring.
	t.Setenv(SecretStoreEnv, "file")
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	selected := New(nil, nil)
	if err := selected.Set("alias", "value", false); err != nil {
		t.Fatal(err)
	}
	if status := selected.Status(ctx, "alias", false); status.State != "ready" {
		t.Fatal(status)
	}
}
