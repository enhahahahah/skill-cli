package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wolvever/skill-cli/internal/outputs"
	"github.com/zalando/go-keyring"
)

// SecretStoreEnv selects where "keyring" references are kept. The OS keyring
// stays the default; "file" opts into the self-contained store below.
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

// DefaultStore backs every "keyring" reference when no store is injected.
func DefaultStore() Store {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(SecretStoreEnv))) {
	case "", "keyring":
		return OSStore{}
	case "file":
		root, err := SettingsRoot()
		if err != nil {
			return failing(&Error{Code: "CREDENTIAL_STORE_UNAVAILABLE", Message: "secret file store is unavailable", Hint: "Set SKILL_CLI_HOME to a writable directory, or unset " + SecretStoreEnv + " to use the OS keyring."})
		}
		return FileStore{Dir: filepath.Join(root, "secrets")}
	}
	return failing(&Error{Code: "CONFIG_ERROR", Message: "unknown secret store", Hint: "Set " + SecretStoreEnv + " to file, or unset it to use the OS keyring."})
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
	return &Error{Code: "CREDENTIAL_STORE_UNAVAILABLE", Message: "secret file store is unavailable", Hint: "Make the secrets directory under the skill-cli settings writable, or unset " + SecretStoreEnv + " to use the OS keyring."}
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
