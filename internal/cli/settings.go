package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/gofrs/flock"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

type settings struct {
	SourceAuth        map[string]hostutil.SourceBinding `json:"source_auth,omitempty"`
	ConfigSource      string                            `json:"config_source,omitempty"`
	CatalogSource     string                            `json:"catalog_source,omitempty"`
	CatalogCredential string                            `json:"catalog_credential,omitempty"`
	Proxy             string                            `json:"proxy,omitempty"`
	NoProxy           string                            `json:"no_proxy,omitempty"`
}

func settingsPath() (string, error) {
	base := os.Getenv("SKILL_CLI_HOME")
	if base == "" {
		var e error
		base, e = os.UserConfigDir()
		if e != nil {
			return "", e
		}
		base = filepath.Join(base, "skill-cli")
	}
	return filepath.Join(base, "settings.json"), nil
}
func readSettings() (settings, error) {
	var s settings
	p, e := settingsPath()
	if e != nil {
		return s, e
	}
	b, e := os.ReadFile(p)
	if errors.Is(e, os.ErrNotExist) || errors.Is(e, syscall.ENOTDIR) {
		return s, nil
	}
	if e != nil {
		return s, e
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if e = d.Decode(&s); e != nil {
		return s, e
	}
	if d.Decode(new(any)) != io.EOF {
		return s, errors.New("invalid settings JSON")
	}
	return s, nil
}
func editSettings(change func(*settings) error) error {
	p, e := settingsPath()
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	lock := flock.New(p + ".lock")
	ok, e := lock.TryLock()
	if e != nil {
		return e
	}
	if !ok {
		return errors.New("settings are being updated by another process")
	}
	defer lock.Close()
	s, e := readSettings()
	if e != nil {
		return e
	}
	if e = change(&s); e != nil {
		return e
	}
	b, e := json.MarshalIndent(s, "", "  ")
	if e != nil {
		return e
	}
	return hostutil.AtomicWrite(p, b, 0600)
}
