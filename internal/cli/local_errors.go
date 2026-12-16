package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/wolvever/skill-cli/internal/capability"
)

const (
	configReadHint   = "Check the file path and read permissions."
	configWriteHint  = "Check directory permissions and disk space, or set SKILL_CLI_HOME to a writable directory."
	configTempHint   = "Check the system temporary directory permissions and disk space."
	configExportHint = "Check the destination directory permissions and disk space."
)

// Only use at local configuration boundaries. Remote errors may include private
// response data and must still go through the source/provider error handlers.
func localConfigFailure(message, hint string, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var fault *capability.Fault
	if errors.As(err, &fault) {
		return err
	}
	return capability.NewFault("CONFIG_ERROR", fmt.Sprintf("%s: %v", message, err), hint, err)
}

func settingsReadError(err error) error {
	return localConfigFailure("cannot read client settings", "Check the settings.json in SKILL_CLI_HOME or the OS user config directory.", err)
}
