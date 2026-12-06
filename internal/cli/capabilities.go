package cli

import (
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/wolvever/skill-cli/internal/capability"
	"sort"
)

type commandSummary struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
}
type flagSummary struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Default     string `json:"default"`
	Description string `json:"description"`
}

func capabilitiesCommand(o *options) *cobra.Command {
	return &cobra.Command{Use: "capabilities [command ...]", Short: "Inspect this executable's interface without reading configuration or connecting", RunE: func(c *cobra.Command, args []string) error {
		if len(args) == 0 {
			return printResult(c, o, map[string]any{"schema_version": 1, "version": effectiveVersion(), "modes": []string{"config", "gateway", "catalog"}, "mcp_transports": []string{"stdio", "http", "sse"}, "api_specs": []string{"openapi-3.0", "openapi-3.1", "openapi-3.2", "swagger-2.0"}, "commands": commandSummaries(c.Root())}, nil)
		}
		selected, remaining, err := c.Root().Find(args)
		if err != nil || len(remaining) != 0 || selected == c.Root() {
			return capability.InvalidArgument("unknown command path; run capabilities to list commands")
		}
		flags := []flagSummary{}
		add := func(f *pflag.Flag) {
			if !f.Hidden {
				flags = append(flags, flagSummary{f.Name, f.Value.Type(), f.DefValue, f.Usage})
			}
		}
		selected.LocalNonPersistentFlags().VisitAll(add)
		selected.InheritedFlags().VisitAll(add)
		selected.PersistentFlags().VisitAll(add)
		sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
		return printResult(c, o, map[string]any{"schema_version": 1, "command": selected.CommandPath(), "usage": selected.UseLine(), "summary": selected.Short, "description": selected.Long, "examples": selected.Example, "invocable": selected.Runnable(), "flags": flags, "commands": commandSummaries(selected)}, nil)
	}}
}
func commandSummaries(c *cobra.Command) []commandSummary {
	out := []commandSummary{}
	for _, child := range c.Commands() {
		if !child.Hidden {
			out = append(out, commandSummary{child.Name(), child.Short})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
