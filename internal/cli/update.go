package cli

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

func updateCommand(o *options) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "update [name]",
		Short: "Refresh installed remote configurations and their definitions",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if o.configExplicit || o.gateway != "" || o.catalogURL != "" {
				return capability.InvalidArgument("update selects installed configurations by positional name in the current profile")
			}
			var name string
			if len(args) == 1 {
				name = args[0]
			}
			ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
			defer cancel()
			data, err := updateBundles(ctx, o, name, force)
			return printResult(c, o, data, err)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Redownload and recheck all selected definitions")
	return cmd
}
