package cli

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

func mcpResourceCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "resource", Short: "List or read resources from one configured MCP provider"}
	run := func(c *cobra.Command, provider, uri, cursor string) error {
		if o.gateway != "" || o.catalogURL != "" {
			return capability.InvalidArgument("resource commands require native local configuration")
		}
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		cfg, err := loadSelectedConfig(ctx, o)
		if err != nil {
			return printResult(c, o, nil, err)
		}
		r := newRuntime(cfg, o)
		defer r.Close()
		data, err := r.MCPResource(ctx, provider, uri, cursor)
		return printResult(c, o, data, err)
	}
	var cursor string
	list := &cobra.Command{Use: "list <provider>", Short: "List one page of allowed MCP resources", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error { return run(c, args[0], "", cursor) }}
	list.Flags().StringVar(&cursor, "cursor", "", "Opaque continuation cursor from the previous resource page")
	read := &cobra.Command{Use: "read <provider> <uri>", Short: "Read one allowed resource through MCP", Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			if args[1] == "" {
				return capability.InvalidArgument("resource URI is required")
			}
			return run(c, args[0], args[1], "")
		}}
	root.AddCommand(list, read)
	return root
}
