package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/gofrs/flock"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/oauthclient"
)

type settings struct {
	CatalogOAuth      *oauthclient.Config               `json:"catalog_oauth,omitempty"`
	CatalogTokenEnv   string                            `json:"catalog_token_env,omitempty"`
	ConfigSource      string                            `json:"config_source,omitempty"`
	CatalogSource     string                            `json:"catalog_source,omitempty"`
	CatalogCredential string                            `json:"catalog_credential,omitempty"`
	Proxy             string                            `json:"proxy,omitempty"`
	NoProxy           string                            `json:"no_proxy,omitempty"`
	SourceAuth        map[string]hostutil.SourceBinding `json:"source_auth,omitempty"`
}

func settingsPath() (string, error) {
	base, e := credentials.SettingsRoot()
	if e != nil {
		return "", e
	}
	return filepath.Join(base, "settings.json"), nil
}

type profileSettings struct {
	ID string `json:"id"`
	settings
}
type settingsDocument struct {
	settings
	ActiveProfile string                     `json:"active_profile,omitempty"`
	Profiles      map[string]profileSettings `json:"profiles,omitempty"`
	SecretStore   string                     `json:"secret_store,omitempty"`
}
type profileSelection struct{ Name, ID string }

var profileName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
var profileID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func validProfileName(name string) bool { return profileName.MatchString(name) }
func readSettingsDocument() (settingsDocument, error) {
	var doc settingsDocument
	p, e := settingsPath()
	if e != nil {
		return doc, e
	}
	f, e := os.Open(p)
	if errors.Is(e, os.ErrNotExist) || errors.Is(e, syscall.ENOTDIR) {
		return doc, nil
	}
	if e != nil {
		return doc, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if e != nil {
		return doc, e
	}
	if len(b) > 1<<20 {
		return doc, errors.New("settings exceed 1 MiB")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if e = d.Decode(&doc); e != nil {
		return doc, e
	}
	if d.Decode(new(any)) != io.EOF {
		return doc, errors.New("invalid settings JSON")
	}
	if len(doc.Profiles) > 64 {
		return doc, errors.New("too many profiles")
	}
	ids := map[string]bool{}
	for name, p := range doc.Profiles {
		if name == "default" || !validProfileName(name) || !profileID.MatchString(p.ID) || ids[p.ID] {
			return doc, errors.New("invalid profile metadata")
		}
		ids[p.ID] = true
	}
	if doc.ActiveProfile != "" && doc.ActiveProfile != "default" {
		if _, ok := doc.Profiles[doc.ActiveProfile]; !ok {
			return doc, errors.New("active profile does not exist")
		}
	}
	if doc.SecretStore != "" && doc.SecretStore != "file" && doc.SecretStore != "keyring" {
		return doc, errors.New("secret_store must be file or keyring")
	}
	return doc, nil
}
func selectSettings(doc settingsDocument, name string) (settings, profileSelection, error) {
	if name == "" {
		name = doc.ActiveProfile
	}
	if name == "" {
		name = "default"
	}
	sel := profileSelection{Name: name}
	if !validProfileName(name) {
		return settings{}, sel, errors.New("invalid profile name")
	}
	if name == "default" {
		return doc.settings, sel, nil
	}
	p, ok := doc.Profiles[name]
	if !ok {
		return settings{}, sel, fmt.Errorf("profile %q does not exist; run config profiles create NAME", name)
	}
	sel.ID = p.ID
	return p.settings, sel, nil
}
func readSelectedSettings(name string) (settings, profileSelection, error) {
	doc, e := readSettingsDocument()
	if e != nil {
		return settings{}, profileSelection{}, e
	}
	return selectSettings(doc, name)
}
func readSettings() (settings, error) { s, _, e := readSelectedSettings(""); return s, e }
func editSettingsDocument(change func(*settingsDocument) error) error {
	p, e := settingsPath()
	if e != nil {
		return settingsReadError(e)
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return localConfigFailure("cannot create settings directory", configWriteHint, e)
	}
	lock := flock.New(p + ".lock")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ok, e := lock.TryLockContext(ctx, 10*time.Millisecond)
	if e != nil {
		return localConfigFailure("cannot lock client settings", configWriteHint, e)
	}
	if !ok {
		return errors.New("settings are being updated by another process")
	}
	defer lock.Close()
	doc, e := readSettingsDocument()
	if e != nil {
		return settingsReadError(e)
	}
	if e = change(&doc); e != nil {
		return e
	}
	b, e := json.MarshalIndent(doc, "", "  ")
	if e != nil {
		return e
	}
	if len(b) > 1<<20 {
		return errors.New("settings exceed 1 MiB")
	}
	return localConfigFailure("cannot save client settings", configWriteHint, hostutil.AtomicWrite(p, b, 0600))
}
func editSelectedSettings(sel profileSelection, change func(*settings) error) error {
	return editSettingsDocument(func(doc *settingsDocument) error {
		current, actual, e := selectSettings(*doc, sel.Name)
		if e != nil {
			return e
		}
		if actual.ID != sel.ID {
			return errors.New("profile changed during command; select it again")
		}
		if e = change(&current); e != nil {
			return e
		}
		if sel.Name == "default" {
			doc.settings = current
		} else {
			doc.Profiles[sel.Name] = profileSettings{ID: sel.ID, settings: current}
		}
		return nil
	})
}
func editSettings(change func(*settings) error) error {
	_, sel, e := readSelectedSettings("")
	if e != nil {
		return e
	}
	return editSelectedSettings(sel, change)
}
func (o *options) readSettings() (settings, error) {
	s, sel, e := readSelectedSettings(o.profile)
	if e == nil && sel.ID != o.profileID {
		return s, errors.New("profile changed during command")
	}
	return s, e
}
func (o *options) editSettings(change func(*settings) error) error {
	return editSelectedSettings(profileSelection{o.profile, o.profileID}, change)
}
