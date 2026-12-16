package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

type updateItem struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Code  string `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

func bundleSourceError(err error) error {
	var status *hostutil.SourceHTTPError
	if errors.As(err, &status) {
		switch status.Status {
		case 404:
			return capability.NewFault("SKILL_CONFIG_NOT_FOUND", "remote configuration was not found", "Verify the configuration URL with the publisher.", nil)
		case 401:
			return capability.NewFault("AUTH_FAILED", "configuration source requires authentication", "Check the configured source credentials.", nil)
		case 403:
			return capability.NewFault("PERMISSION_DENIED", "configuration source denied access", "Check access to the configuration.", nil)
		}
	}
	return err
}

func updateBundles(ctx context.Context, o *options, name string, force bool) (any, error) {
	bundles, err := readBundles(o)
	if err != nil {
		return nil, err
	}
	singles, err := readSingleProviders(o)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for alias, b := range bundles {
		if hostutil.RemoteURL(b.Source) == nil && (name == "" || alias == name) {
			names = append(names, alias)
		}
	}
	for alias, rec := range singles {
		if hostutil.RemoteURL(rec.Source) == nil && (name == "" || alias == name) {
			names = append(names, alias)
		}
	}
	if name != "" && len(names) == 0 {
		return nil, capability.NewFault("SKILL_CONFIG_NOT_FOUND", "no installed remote configuration with that name", "Import a remote configuration or check its local name.", nil)
	}
	sort.Strings(names)
	items := make([]updateItem, 0, len(names))
	counts := map[string]int{"updated": 0, "unchanged": 0, "failed": 0}
	for _, alias := range names {
		var changed bool
		var err error
		if b, ok := bundles[alias]; ok {
			changed, err = updateBundle(ctx, o, b, force)
		} else {
			changed, err = updateSingleProvider(ctx, o, singles[alias], force)
		}
		item := updateItem{Name: alias, State: "unchanged"}
		if err != nil {
			item.State = "failed"
			item.Code, _ = capability.ErrorDetails(err)
			item.Error = err.Error()
		} else if changed {
			item.State = "updated"
		}
		counts[item.State]++
		items = append(items, item)
	}
	result := map[string]any{"items": items, "updated": counts["updated"], "unchanged": counts["unchanged"], "failed": counts["failed"]}
	if counts["failed"] != 0 {
		return result, capability.NewFault("UPDATE_FAILED", "one or more configurations could not be updated", "Check the failed entries. Any previous installation is still available.", nil)
	}
	return result, nil
}

func updateBundle(ctx context.Context, o *options, old installedBundle, force bool) (bool, error) {
	tag := old.ETag
	if force {
		tag = ""
	}
	got, err := hostutil.FetchVersionedSource(ctx, old.Source, o.maxBytes, "", tag)
	if err != nil {
		return false, bundleSourceError(err)
	}
	next := old
	if !got.NotModified {
		next.Config, next.ETag = got.Data, got.ETag
	}
	next, prepared, err := prepareBundle(ctx, o, next, old, force)
	if err != nil {
		return false, err
	}
	prevBytes, err := json.Marshal(old)
	if err != nil {
		return false, err
	}
	nextBytes, err := json.Marshal(next)
	if err != nil {
		return false, err
	}
	if bytes.Equal(prevBytes, nextBytes) {
		return false, nil
	}
	if err = commitBundle(ctx, o, next, &old, prepared); err != nil {
		return false, err
	}
	return true, nil
}

func updateSingleProvider(ctx context.Context, o *options, old installedProvider, force bool) (bool, error) {
	p := old.Config.Providers[old.Name]
	next := old
	next.Config.Providers = map[string]capability.ProviderConfig{}
	dir, err := registryDir(o)
	if err != nil {
		return false, err
	}
	validate := p
	var snap bundleSpec
	var stage string
	if p.Type == "openapi" {
		validate.Spec = old.Source
		stage, err = os.MkdirTemp("", "skill-cli-provider-stage-")
		if err != nil {
			return false, localConfigFailure("cannot create temporary specification directory", configTempHint, err)
		}
		defer os.RemoveAll(stage)
		oldSpec := bundleSpec{}
		if !force && p.SpecBaseURL == old.Source && p.Spec != old.Source {
			base := filepath.Base(p.Spec)
			oldSpec = bundleSpec{Digest: strings.TrimSuffix(base, ".json"), ETag: old.SourceETag}
		}
		snap, _, err = fetchBundleSpec(ctx, o.maxBytes, old.Name, validate, dir, stage, oldSpec, force)
		if err != nil {
			return false, err
		}
		next.SourceETag = snap.ETag
		validate = bundleSnapshotProvider(validate, stage, snap)
		next.Config.Providers[old.Name] = bundleSnapshotProvider(p, dir, snap)
		published := next.Config.Providers[old.Name]
		if p.Spec == old.Source {
			next.Config.Providers[old.Name] = p // The original import selected a live reference.
		} else if next.Config.Revision > 0 && published.Spec != p.Spec {
			next.Config.Revision++
		}
	} else {
		next.Config.Providers[old.Name] = p
	}
	if p.Type == "http" {
		if err := hostutil.RemoteURL(p.URL); err != nil {
			return false, bundleProviderFailure("invalid HTTP provider URL", old.Name, err)
		}
	} else {
		config := next.Config
		config.Providers = map[string]capability.ProviderConfig{old.Name: validate}
		r := newRuntime(config, o)
		caps, err := r.ExportCatalog(ctx, old.Name)
		r.Close()
		if err != nil {
			return false, bundleProviderFailure("provider validation or discovery failed", old.Name, err)
		}
		if publicInstalledCatalog(next.Config.Providers[old.Name], o) {
			next.Capabilities = caps
		} else {
			next.Capabilities = nil
		}
	}
	if p.Type == "openapi" && p.Spec != old.Source {
		if err := promoteBundleSpec(dir, stage, snap, o.maxBytes); err != nil {
			return false, localConfigFailure("could not save validated specification for provider "+old.Name, configWriteHint, err)
		}
	}
	previous, err := json.Marshal(old)
	if err != nil {
		return false, err
	}
	replacement, err := json.Marshal(next)
	if err != nil {
		return false, err
	}
	if bytes.Equal(previous, replacement) {
		return false, nil
	}
	lock := flock.New(filepath.Join(dir, "install.lock"))
	ok, err := lock.TryLockContext(ctx, 20*time.Millisecond)
	if err != nil {
		return false, localConfigFailure("cannot lock installation registry", configWriteHint, err)
	}
	if !ok {
		return false, capability.InvalidArgument("registry installation is busy")
	}
	defer lock.Close()
	singles, err := readSingleProviders(o)
	if err != nil {
		return false, err
	}
	current, err := json.Marshal(singles[old.Name])
	if err != nil {
		return false, err
	}
	if !bytes.Equal(previous, current) {
		return false, capability.NewFault("CONFIG_CHANGED", fmt.Sprintf("provider %s changed during update", old.Name), "Inspect the current installation and retry.", nil)
	}
	return true, saveInstalled(o, next)
}
