package cli

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

func profilesCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "profiles", Short: "Manage isolated named settings and OAuth namespaces"}
	root.AddCommand(&cobra.Command{Use: "create <name>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		if !validProfileName(a[0]) {
			return capability.InvalidArgument("profile name must start with a lowercase letter and contain at most 32 lowercase letters, digits, _ or -")
		}
		err := editSettingsDocument(func(doc *settingsDocument) error {
			if a[0] == "default" {
				return errors.New("default profile already exists")
			}
			if _, ok := doc.Profiles[a[0]]; ok {
				return errors.New("profile already exists")
			}
			if len(doc.Profiles) >= 64 {
				return errors.New("at most 64 named profiles are supported")
			}
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				return err
			}
			if doc.Profiles == nil {
				doc.Profiles = map[string]profileSettings{}
			}
			doc.Profiles[a[0]] = profileSettings{ID: hex.EncodeToString(id[:])}
			return nil
		})
		return printResult(c, o, map[string]string{"profile": a[0], "state": "created"}, err)
	}})
	root.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		doc, err := readSettingsDocument()
		if err != nil {
			return err
		}
		active := doc.ActiveProfile
		if active == "" {
			active = "default"
		}
		names := []string{"default"}
		for name := range doc.Profiles {
			names = append(names, name)
		}
		sort.Strings(names)
		items := []map[string]any{}
		for _, name := range names {
			items = append(items, map[string]any{"name": name, "active": name == active, "selected": name == o.profile})
		}
		return printResult(c, o, items, nil)
	}})
	root.AddCommand(&cobra.Command{Use: "use <name>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		err := editSettingsDocument(func(doc *settingsDocument) error {
			if !validProfileName(a[0]) {
				return capability.InvalidArgument("invalid profile name")
			}
			if _, _, err := selectSettings(*doc, a[0]); err != nil {
				return err
			}
			doc.ActiveProfile = a[0]
			return nil
		})
		return printResult(c, o, map[string]string{"profile": a[0], "state": "active"}, err)
	}})
	root.AddCommand(&cobra.Command{Use: "delete <name>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		err := editSettingsDocument(func(doc *settingsDocument) error {
			if !validProfileName(a[0]) {
				return capability.InvalidArgument("invalid profile name")
			}
			if a[0] == "default" {
				return errors.New("default profile cannot be deleted")
			}
			if doc.ActiveProfile == a[0] {
				return errors.New("active profile cannot be deleted; explicitly use another profile first")
			}
			if _, ok := doc.Profiles[a[0]]; !ok {
				return errors.New("profile does not exist")
			}
			delete(doc.Profiles, a[0])
			return nil
		})
		return printResult(c, o, map[string]any{"profile": a[0], "state": "deleted", "credentials_deleted": false}, err)
	}})
	return root
}

// Named profiles own distinct OAuth storage identities even with the exact same
// config path, provider, server and client ID. Never write the namespace to a
// provider document or mutate the OAuth config supplied by the user.
func (o *options) oauthProvider(name string, p capability.ProviderConfig) capability.ProviderConfig {
	if o.profileID == "" || capability.OAuthConfig(p) == nil {
		return p
	}
	original := p.OAuthProfile
	if original == "" {
		original = name
	}
	raw, _ := json.Marshal([]string{"skill-cli-profile-v1", o.profileID, original})
	sum := sha256.Sum256(raw)
	p.OAuthProfile = "profile:" + hex.EncodeToString(sum[:])
	return p
}
func (o *options) profiledConfig(cfg capability.Config) capability.Config {
	copy := cfg
	copy.Providers = make(map[string]capability.ProviderConfig, len(cfg.Providers))
	for name, p := range cfg.Providers {
		copy.Providers[name] = o.oauthProvider(name, p)
	}
	return copy
}
