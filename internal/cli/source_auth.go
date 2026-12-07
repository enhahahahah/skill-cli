package cli

import (
	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

func sourceAuthCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "source-auth", Short: "Bind private configuration/specification origins to local credential references"}
	var keyring, env, header string
	set := &cobra.Command{Use: "set <origin>", Args: cobra.ExactArgs(1), Short: "Save a source credential reference; never accepts token values", RunE: func(c *cobra.Command, args []string) error {
		binding := hostutil.SourceBinding{Header: header, Keyring: keyring, Env: env}
		if err := hostutil.ValidateSourceBinding(args[0], binding); err != nil {
			return capability.InvalidArgument(err.Error())
		}
		origin, _ := hostutil.SourceOrigin(args[0])
		err := o.editSettings(func(s *settings) error {
			if s.SourceAuth == nil {
				s.SourceAuth = map[string]hostutil.SourceBinding{}
			}
			s.SourceAuth[origin] = binding
			_, err := hostutil.NewSourceAccess(s.SourceAuth, o.credentialStore)
			return err
		})
		return printResult(c, o, map[string]any{"origin": origin, "binding": binding}, err)
	}}
	set.Flags().StringVar(&keyring, "keyring", "", "Secret store item name")
	set.Flags().StringVar(&env, "env", "", "Environment variable name")
	set.Flags().StringVar(&header, "header", "Authorization", "Credential header; Authorization uses Bearer, other headers use the raw credential")
	root.AddCommand(set, &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		s, err := o.readSettings()
		return printResult(c, o, s.SourceAuth, err)
	}}, &cobra.Command{Use: "delete <origin>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		origin, err := hostutil.SourceOrigin(args[0])
		if err != nil {
			return capability.InvalidArgument(err.Error())
		}
		err = o.editSettings(func(s *settings) error { delete(s.SourceAuth, origin); return nil })
		return printResult(c, o, map[string]any{"origin": origin, "deleted": err == nil}, err)
	}})
	return root
}
