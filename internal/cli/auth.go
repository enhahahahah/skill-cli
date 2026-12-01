package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"sort"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/credentials"
)

func authCommand(o *options) *cobra.Command {
	auth := &cobra.Command{Use: "auth", Short: "Manage named credentials and explicit MCP OAuth logins", Long: "Store named secrets and OAuth sessions in the OS keyring. OAuth login uses public clients, PKCE and a loopback callback. No plaintext fallback or credential export command is provided."}
	local := func() error {
		if o.gateway != "" {
			return capability.InvalidArgument("auth commands run on the trusted credential host; omit --gateway")
		}
		return nil
	}
	var fromEnv string
	var stdin, replace bool
	set := &cobra.Command{Use: "set <name>", Short: "Store an OS keyring secret from stdin or an environment variable", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if err := local(); err != nil {
			return err
		}
		var value string
		if fromEnv != "" {
			if !credentials.ValidEnv(fromEnv) {
				return capability.InvalidArgument("from-env must name an environment variable")
			}
			var ok bool
			value, ok = os.LookupEnv(fromEnv)
			if !ok || value == "" {
				return capability.NewFault("AUTH_FAILED", "source environment variable is unset or empty", "Set the named variable in the trusted host, or pipe a token using --stdin.", nil)
			}
		} else if stdin {
			b, err := io.ReadAll(io.LimitReader(c.InOrStdin(), credentials.MaxSecretBytes+3))
			if err != nil {
				return capability.InvalidArgument("could not read credential stdin")
			}
			value = string(b)
		} else {
			return capability.InvalidArgument("choose --stdin or --from-env NAME; secret values are not accepted as arguments")
		}
		err := credentials.New(nil, o.credentialStore).Set(args[0], value, replace)
		if err != nil {
			return printResult(c, o, nil, capability.CredentialFault(err))
		}
		return printResult(c, o, map[string]any{"name": args[0], "source": "keyring", "state": "stored"}, nil)
	}}
	set.Flags().StringVar(&fromEnv, "from-env", "", "Read a secret from this environment variable name")
	set.Flags().BoolVar(&stdin, "stdin", false, "Read a single-line token from stdin, not JSON")
	set.Flags().BoolVar(&replace, "replace", false, "Intentionally replace an existing keyring item for token rotation")
	set.MarkFlagsMutuallyExclusive("from-env", "stdin")
	remove := &cobra.Command{Use: "delete <name>", Short: "Remove one named OS keyring item; does not revoke the provider token", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if err := local(); err != nil {
			return err
		}
		err := credentials.New(nil, o.credentialStore).Delete(args[0])
		if err != nil {
			return printResult(c, o, nil, capability.CredentialFault(err))
		}
		return printResult(c, o, map[string]any{"name": args[0], "source": "keyring", "state": "deleted"}, nil)
	}}
	var check bool
	var oauth bool
	status := &cobra.Command{Use: "status [name]", Short: "Check configured credential sources without displaying secrets", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if err := local(); err != nil {
			return err
		}
		if o.catalogURL != "" && oauth {
			return capability.InvalidArgument("MCP OAuth commands require a native provider config; use explicit --config or catalog clear")
		}
		cfg := capability.Config{}
		var err error
		if o.catalogURL == "" {
			cfg, err = capability.LoadConfigContext(c.Context(), o.config)
			// A named OS item can be checked before the user creates a config. An
			// explicitly supplied missing/invalid config is never silently ignored.
			if err != nil {
				if len(args) != 1 || c.Root().PersistentFlags().Changed("config") {
					return err
				}
				if _, statErr := os.Stat(o.config); !errors.Is(statErr, os.ErrNotExist) {
					return err
				}
				cfg = capability.Config{}
			}
		}

		if oauth {
			return oauthStatus(c, o, args, cfg)
		}
		names := []string{}
		if o.catalogURL != "" && len(args) == 0 && o.catalogCredential != "" {
			names = append(names, o.catalogCredential)
		}
		if len(args) == 1 {
			if !credentials.ValidName(args[0]) {
				return capability.InvalidArgument("invalid credential alias")
			}
			names = append(names, args[0])
		} else {
			for name := range cfg.Credentials {
				names = append(names, name)
			}
			sort.Strings(names)
		}
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		resolver := credentials.New(cfg.Credentials, o.credentialStore)
		items := []credentials.Status{}
		failed := false
		for _, name := range names {
			item := resolver.Status(ctx, name, check)
			if item.State == "unavailable" {
				failed = true
			}
			items = append(items, item)
		}
		var failure error
		if failed {
			failure = capability.NewFault("AUTH_FAILED", "one or more credential sources are unavailable", "Inspect data for source state/code; fix credentials on the trusted host. No provider request was sent.", nil)
		}
		return printResult(c, o, items, failure)
	}}
	status.Flags().BoolVar(&check, "check", false, "Also execute configured secret-manager commands to check their output (10s per command maximum)")
	status.Flags().BoolVar(&oauth, "oauth", false, "Inspect local OAuth session state for provider names; never refresh or contact the provider")
	status.MarkFlagsMutuallyExclusive("check", "oauth")
	auth.AddCommand(set, status, remove)
	auth.AddCommand(oauthCommands(o)...)
	return auth
}
