package cli

import (
	"runtime"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/credentials"
)

// keyringBackend names the OS keyring of this platform, for display only.
func keyringBackend() string {
	switch runtime.GOOS {
	case "windows":
		return "Windows Credential Manager"
	case "darwin":
		return "macOS Keychain"
	default:
		return "Linux Secret Service"
	}
}

// secretStoreCommand shows or changes the store behind every "keyring"
// reference and OAuth session. The choice applies to every profile.
// SKILL_CLI_SECRET_STORE has priority over the saved choice.
func secretStoreCommand(o *options) *cobra.Command {
	return &cobra.Command{Use: "secret-store [file|keyring]", Short: "Show or change where secrets are kept: owner-only files or the OS keyring", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if len(args) == 1 {
			if args[0] != "file" && args[0] != "keyring" {
				return capability.InvalidArgument("choose file or keyring")
			}
			if err := editSettingsDocument(func(doc *settingsDocument) error {
				doc.SecretStore = args[0]
				return nil
			}); err != nil {
				return printResult(c, o, nil, err)
			}
		}
		store, source := credentials.StoreSelection()
		data := map[string]any{"store": credentials.StoreName(store), "source": source}
		if file, ok := store.(credentials.FileStore); ok {
			data["location"] = file.Dir
		} else if credentials.StoreName(store) == "keyring" {
			data["backend"] = keyringBackend()
		}
		if len(args) == 1 {
			data["state"] = "saved"
		}
		return printResult(c, o, data, nil)
	}}
}
