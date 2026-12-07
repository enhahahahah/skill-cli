package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wolvever/skill-cli/internal/outputs"
	"github.com/zalando/go-keyring"
)

// SecretStoreEnv overrides the store for one process: "file" for the file
// store below, or "keyring" for the OS keyring.
const SecretStoreEnv = "SKILL_CLI_SECRET_STORE"

// SettingsRoot is the directory that holds settings.json. SKILL_CLI_HOME
// overrides it, and the file store keeps its secrets beside the settings.
func SettingsRoot() (string, error) {
	if base := os.Getenv("SKILL_CLI_HOME"); base != "" {
		return base, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "skill-cli"), nil
}

// DefaultFileStore is the default on every platform: owner-only files beside
// the settings.
func DefaultFileStore() Store {
	root, err := SettingsRoot()
	if err != nil {
		return failing(&Error{Code: "CREDENTIAL_STORE_UNAVAILABLE", Message: "secret file store is unavailable", Hint: "Set SKILL_CLI_HOME to a writable directory."})
	}
	return FileStore{Dir: filepath.Join(root, "secrets")}
}

// savedStore reads the choice that "config secret-store" saved in settings.json.
// The choice applies to every profile. An unreadable file gives no choice.
func savedStore() string {
	root, err := SettingsRoot()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(root, "settings.json"))
	if err != nil || len(data) > 1<<20 {
		return ""
	}
	var document struct {
		SecretStore string `json:"secret_store"`
	}
	if json.Unmarshal(data, &document) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(document.SecretStore))
}

// StoreSelection returns the store behind every "keyring" reference when no
// store is injected, and where the choice comes from: "environment",
// "setting" or "default". The environment variable has priority over the
// saved choice. The file store is the default.
func StoreSelection() (Store, string) {
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv(SecretStoreEnv))); raw != "" {
		switch raw {
		case "file":
			return DefaultFileStore(), "environment"
		case "keyring":
			return OSStore{}, "environment"
		}
		return failing(&Error{Code: "CONFIG_ERROR", Message: "unknown secret store", Hint: "Set " + SecretStoreEnv + " to file or keyring, or unset it."}), "environment"
	}
	switch savedStore() {
	case "keyring":
		return OSStore{}, "setting"
	case "file":
		return DefaultFileStore(), "setting"
	}
	return DefaultFileStore(), "default"
}

// StoreName is "file" or "keyring", or "unknown" for a store that fails on use.
func StoreName(store Store) string {
	switch store.(type) {
	case FileStore:
		return "file"
	case OSStore:
		return "keyring"
	}
	return "unknown"
}

func DefaultStore() Store {
	store, _ := StoreSelection()
	return store
}

type failedStore struct{ err error }

func failing(err error) Store { return failedStore{err} }

func (s failedStore) Get(string) (string, error) { return "", s.err }
func (s failedStore) Set(_, _ string) error      { return s.err }
func (s failedStore) Delete(string) error        { return s.err }

// FileStore keeps each secret in one owner-only file named by a hash of its
// name. Values are plain text: protection is the OS file permission, not
// encryption, and it is not a boundary against the same OS user. Writes are
// atomic, so a reader sees the previous or the next complete value.
type FileStore struct{ Dir string }

func (f FileStore) path(name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(f.Dir, hex.EncodeToString(sum[:]))
}

func (f FileStore) unavailable() error {
	return &Error{Code: "CREDENTIAL_STORE_UNAVAILABLE", Message: "secret file store is unavailable", Hint: "Make the secrets directory under the skill-cli settings writable, or run skill-cli config secret-store keyring."}
}

func (f FileStore) Get(name string) (string, error) {
	path := f.path(name)
	// Reading never creates anything: an absent directory also means "not found".
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return "", keyring.ErrNotFound
	} else if err != nil {
		return "", f.unavailable()
	}
	data, err := outputs.ReadBounded(path, MaxStoredBytes)
	if err != nil {
		return "", f.unavailable()
	}
	return string(data), nil
}

func (f FileStore) Set(name, value string) error {
	if len(value) > MaxStoredBytes {
		return keyring.ErrSetDataTooBig
	}
	if err := os.MkdirAll(f.Dir, 0700); err != nil {
		return f.unavailable()
	}
	if err := outputs.Private(f.Dir, true); err != nil {
		return f.unavailable()
	}
	if err := outputs.WriteFile(f.path(name), []byte(value), true); err != nil {
		return f.unavailable()
	}
	return nil
}

func (f FileStore) Delete(name string) error {
	if err := os.Remove(f.path(name)); errors.Is(err, fs.ErrNotExist) {
		return keyring.ErrNotFound
	} else if err != nil {
		return f.unavailable()
	}
	return nil
}
