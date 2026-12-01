package cli

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/oauthclient"
)

func oauthCommands(o *options) []*cobra.Command {
	manager := func(ctx context.Context, name string) (*oauthclient.Manager, error) {
		if o.catalogURL != "" {
			return nil, capability.InvalidArgument("MCP OAuth commands require a native provider config; use explicit --config or catalog clear")
		}
		if o.gateway != "" {
			return nil, capability.InvalidArgument("auth commands run on the trusted host; omit --gateway")
		}
		cfg, e := capability.LoadConfigContext(ctx, o.config)
		if e != nil {
			return nil, e
		}
		p, ok := cfg.Providers[name]
		if !ok {
			return nil, capability.NewFault("NOT_FOUND", "unknown OAuth provider", "Run skill-cli list.", nil)
		}
		return capability.OAuthManager(name, o.oauthProvider(name, p), o.credentialStore)
	}
	discover := &cobra.Command{Use: "discover <provider>", Short: "Inspect OAuth metadata without registering or logging in", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		m, e := manager(c.Context(), a[0])
		if e != nil {
			return printResult(c, o, nil, e)
		}
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		d, e := m.Discover(ctx)
		return printResult(c, o, d, capability.CredentialFault(e))
	}}
	var browser, device bool
	var loginTimeout time.Duration
	login := &cobra.Command{Use: "login <provider>", Short: "Authorize a remote MCP provider with PKCE or explicit device consent", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		if loginTimeout <= 0 {
			return capability.InvalidArgument("login-timeout must be positive")
		}
		m, e := manager(c.Context(), a[0])
		if e != nil {
			return printResult(c, o, nil, e)
		}
		if device {
			ctx, cancel := context.WithTimeout(c.Context(), loginTimeout)
			defer cancel()
			e = m.LoginDevice(ctx, func(raw, code string) error {
				fmt.Fprintln(c.ErrOrStderr(), "Open this URL and enter the code to authorize "+a[0]+":\n"+raw+"\nCode: "+code)
				if browser {
					return openBrowser(ctx, raw)
				}
				return nil
			})
			if e != nil {
				return printResult(c, o, nil, capability.CredentialFault(e))
			}
			s, e := m.Status(ctx)
			return printResult(c, o, map[string]any{"provider": a[0], "oauth": s}, capability.CredentialFault(e))
		}
		cfg, e := capability.LoadConfigContext(c.Context(), o.config)
		if e != nil {
			return e
		}
		callback, e := oauthclient.NewCallback(cfg.Providers[a[0]].OAuth.RedirectURL)
		if e != nil {
			return printResult(c, o, nil, capability.CredentialFault(e))
		}
		defer callback.Close()
		ctx, cancel := context.WithTimeout(c.Context(), loginTimeout)
		defer cancel()
		e = m.Login(ctx, callback.URL, callback.Fetch(func(raw string) error {
			fmt.Fprintln(c.ErrOrStderr(), "Open this URL in your browser to authorize "+a[0]+":\n"+raw)
			if browser {
				return openBrowser(ctx, raw)
			}
			return nil
		}))
		if e != nil {
			return printResult(c, o, nil, capability.CredentialFault(e))
		}
		s, e := m.Status(ctx)
		return printResult(c, o, map[string]any{"provider": a[0], "oauth": s}, capability.CredentialFault(e))
	}}
	login.Flags().BoolVar(&browser, "browser", false, "Also open the authorization URL in the system browser")
	login.Flags().BoolVar(&device, "device", false, "Use advertised device authorization with a pre-registered client")
	login.Flags().DurationVar(&loginTimeout, "login-timeout", 5*time.Minute, "Deadline for explicit browser consent and local callback")
	var revoke bool
	logout := &cobra.Command{Use: "logout <provider>", Short: "Delete the OAuth session; optionally revoke remote tokens first", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		m, e := manager(c.Context(), a[0])
		if e != nil {
			return printResult(c, o, nil, e)
		}
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		if revoke {
			e = m.RevokeLogout(ctx)
		} else {
			e = m.Logout(ctx)
		}
		if e != nil {
			return printResult(c, o, nil, capability.CredentialFault(e))
		}
		return printResult(c, o, map[string]any{"provider": a[0], "state": "logged_out", "revoked": revoke}, nil)
	}}
	logout.Flags().BoolVar(&revoke, "revoke", false, "Revoke refresh/access tokens before local deletion; retain local session on failure")
	return []*cobra.Command{discover, login, logout}
}
func oauthStatus(c *cobra.Command, o *options, args []string, cfg capability.Config) error {
	names := []string{}
	if len(args) > 0 {
		names = append(names, args[0])
	} else {
		for name, p := range cfg.Providers {
			if p.OAuth != nil {
				names = append(names, name)
			}
		}
		sort.Strings(names)
	}
	ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
	defer cancel()
	items := []map[string]any{}
	for _, name := range names {
		p, ok := cfg.Providers[name]
		if !ok {
			return capability.NewFault("NOT_FOUND", "unknown OAuth provider", "Run skill-cli list.", nil)
		}
		m, e := capability.OAuthManager(name, o.oauthProvider(name, p), o.credentialStore)
		if e != nil {
			return printResult(c, o, nil, e)
		}
		s, e := m.Status(ctx)
		if e != nil {
			return printResult(c, o, nil, capability.CredentialFault(e))
		}
		items = append(items, map[string]any{"provider": name, "oauth": s})
	}
	return printResult(c, o, items, nil)
}
func openBrowser(ctx context.Context, raw string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", raw)
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", raw)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", raw)
	}
	// The URL is still printed if opening fails; allow manual opening instead.
	_ = cmd.Run()
	return nil
}
