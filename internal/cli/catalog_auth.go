package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
	"github.com/wolvever/skill-cli/internal/oauthclient"
)

// Only an explicit local operator action may establish an OAuth binding.
// Do not use the config/source loader: remote documents cannot select local
// client-secret references, custom trust roots or private network exceptions.
func readCatalogOAuth(resource, filename string) (*oauthclient.Config, error) {
	if filename == "" {
		return nil, nil
	}
	bad := func() (*oauthclient.Config, error) {
		return nil, capability.InvalidArgument("oauth-config must be a trusted local regular JSON file of at most 1 MiB containing only OAuth configuration fields")
	}
	if strings.Contains(filename, "://") {
		return bad()
	}
	original, err := os.Lstat(filename)
	if err != nil || !original.Mode().IsRegular() || original.Size() > 1<<20 {
		return bad()
	}
	f, err := os.Open(filename)
	if err != nil {
		return bad()
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(original, st) || st.Size() > 1<<20 {
		return bad()
	}
	body, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(body) > 1<<20 || bytes.Equal(bytes.TrimSpace(body), []byte("null")) {
		return bad()
	}
	var cfg oauthclient.Config
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if dec.Decode(&cfg) != nil || dec.Decode(new(any)) != io.EOF {
		return bad()
	}
	if cfg.Network != nil && cfg.Network.CAFile != "" && !filepath.IsAbs(cfg.Network.CAFile) {
		abs, err := filepath.Abs(filepath.Join(filepath.Dir(filename), cfg.Network.CAFile))
		if err != nil {
			return bad()
		}
		cfg.Network.CAFile = abs
	}
	if err := oauthclient.Validate(resource, cfg); err != nil {
		return nil, catalogOAuthFault(err)
	}
	return &cfg, nil
}

func catalogOAuthManager(o *options) (*oauthclient.Manager, error) {
	if o.catalogURL == "" || o.catalogOAuth == nil || o.catalogCredential != "" || o.catalogTokenEnv != "" {
		return nil, capability.InvalidArgument("select a catalog configured with catalog use URL --oauth-config LOCAL_FILE; OAuth cannot combine with bootstrap credentials")
	}
	validation, err := catalog.New(catalog.Options{BaseURL: o.catalogURL, Token: "configuration-validation", MaxBytes: o.maxBytes})
	if err != nil {
		return nil, err
	}
	validation.CloseIdleConnections()
	// The dedicated marker prevents a catalog login being reused as an MCP
	// provider login, even when an operator deliberately shares the same URL.
	raw, _ := json.Marshal([]string{"skill-cli-catalog-oauth-v1", o.profileID, o.catalogURL})
	sum := sha256.Sum256(raw)
	m, err := oauthclient.New(o.catalogURL, "catalog:"+hex.EncodeToString(sum[:]), *o.catalogOAuth, o.credentialStore)
	return m, catalogOAuthFault(err)
}

func catalogAuthCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "auth", Short: "Explicit OAuth consent and session management for the selected catalog"}
	root.AddCommand(&cobra.Command{Use: "discover", Args: cobra.NoArgs, Short: "Read protected-resource and issuer metadata without login", RunE: func(c *cobra.Command, _ []string) error {
		m, err := catalogOAuthManager(o)
		if err != nil {
			return printResult(c, o, nil, err)
		}
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		d, err := m.Discover(ctx)
		return printResult(c, o, d, catalogOAuthFault(err))
	}})
	root.AddCommand(&cobra.Command{Use: "status", Args: cobra.NoArgs, Short: "Read local session status without refreshing or probing authorization", RunE: func(c *cobra.Command, _ []string) error {
		m, err := catalogOAuthManager(o)
		if err != nil {
			return printResult(c, o, nil, err)
		}
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		s, err := m.Status(ctx)
		return printResult(c, o, s, catalogOAuthFault(err))
	}})
	var device, browser bool
	var timeout time.Duration
	login := &cobra.Command{Use: "login", Args: cobra.NoArgs, Short: "Authorize the selected catalog with PKCE or advertised device consent", RunE: func(c *cobra.Command, _ []string) error {
		if timeout <= 0 {
			return capability.InvalidArgument("login-timeout must be positive")
		}
		m, err := catalogOAuthManager(o)
		if err != nil {
			return printResult(c, o, nil, err)
		}
		ctx, cancel := context.WithTimeout(c.Context(), timeout)
		defer cancel()
		if device {
			err = m.LoginDevice(ctx, func(raw, code string) error {
				fmt.Fprintln(c.ErrOrStderr(), "Open this URL and enter the code to authorize the catalog:\n"+raw+"\nCode: "+code)
				if browser {
					return openBrowser(ctx, raw)
				}
				return nil
			})
		} else {
			callback, e := oauthclient.NewCallback(o.catalogOAuth.RedirectURL)
			if e != nil {
				return printResult(c, o, nil, catalogOAuthFault(e))
			}
			defer callback.Close()
			err = m.Login(ctx, callback.URL, callback.Fetch(func(raw string) error {
				fmt.Fprintln(c.ErrOrStderr(), "Open this URL in your browser to authorize the catalog:\n"+raw)
				if browser {
					return openBrowser(ctx, raw)
				}
				return nil
			}))
		}
		if err != nil {
			return printResult(c, o, nil, catalogOAuthFault(err))
		}
		s, err := m.Status(ctx)
		return printResult(c, o, s, catalogOAuthFault(err))
	}}
	login.Flags().BoolVar(&device, "device", false, "Use advertised device authorization with a pre-registered client")
	login.Flags().BoolVar(&browser, "browser", false, "Also open the consent URL in the system browser")
	login.Flags().DurationVar(&timeout, "login-timeout", 5*time.Minute, "Deadline for explicit consent")
	var revoke bool
	logout := &cobra.Command{Use: "logout", Args: cobra.NoArgs, Short: "Remove this local session; optionally revoke remote tokens first", RunE: func(c *cobra.Command, _ []string) error {
		m, err := catalogOAuthManager(o)
		if err != nil {
			return printResult(c, o, nil, err)
		}
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		if revoke {
			err = m.RevokeLogout(ctx)
		} else {
			err = m.Logout(ctx)
		}
		if err != nil {
			return printResult(c, o, nil, catalogOAuthFault(err))
		}
		return printResult(c, o, map[string]any{"state": "logged_out", "revoked": revoke}, nil)
	}}
	logout.Flags().BoolVar(&revoke, "revoke", false, "Revoke remote refresh/access tokens before local deletion; retain session on failure")
	root.AddCommand(login, logout)
	return root
}

// Keep recovery instructions in the catalog command namespace while preserving
// the OAuth layer's deliberately redacted diagnostic and storage guidance.
func catalogOAuthFault(err error) error {
	converted := capability.CredentialFault(err)
	var f *capability.Fault
	if !errors.As(converted, &f) {
		return converted
	}
	hint := strings.NewReplacer("auth login PROVIDER", "catalog auth login", "auth logout PROVIDER", "catalog auth logout", "auth discover PROVIDER", "catalog auth discover", "auth discover to", "catalog auth discover to").Replace(f.Hint)
	return capability.NewFault(f.Code, f.Message, hint, f.Cause)
}
