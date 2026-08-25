package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/fize/kumquat/kumctl/internal/config"
	"github.com/spf13/cobra"
)

func NewConfigCmd(rootOpts *RootOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Modify kumctl configuration and context settings",
		Long:  `Manage contexts, server endpoints, and credentials used by kumctl.`,
	}

	cmd.AddCommand(
		newConfigViewCmd(rootOpts),
		newConfigUseContextCmd(rootOpts),
		newConfigSetContextCmd(rootOpts),
		newConfigDeleteContextCmd(rootOpts),
	)

	return cmd
}

func newConfigViewCmd(rootOpts *RootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "view",
		Short: "Display current configuration settings",
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := config.Load()
			if err != nil {
				return err
			}
			b, _ := json.Marshal(s)
			return rootOpts.Print(b)
		},
	}
}

func newConfigUseContextCmd(rootOpts *RootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "use-context <name>",
		Short: "Set the current active context",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			s, err := config.Load()
			if err != nil {
				return err
			}
			if _, exists := s.Contexts[name]; !exists {
				return fmt.Errorf("context %q does not exist", name)
			}
			s.CurrentContext = name
			if err := config.Save(s); err != nil {
				return err
			}
			fmt.Fprintf(rootOpts.Out, "Switched to context %q.\n", name)
			return nil
		},
	}
}

type setContextOptions struct {
	server string
	token  string
}

func newConfigSetContextCmd(rootOpts *RootOptions) *cobra.Command {
	opts := &setContextOptions{}

	cmd := &cobra.Command{
		Use:   "set-context <name>",
		Short: "Set or update a context entry in configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			s, err := config.Load()
			if err != nil {
				return err
			}
			ep := s.Contexts[name]
			if opts.server != "" {
				ep.Server = opts.server
			}
			if opts.token != "" {
				ep.Token = opts.token
			}
			if ep.Server == "" {
				ep.Server = "http://127.0.0.1:8080"
			}
			s.Contexts[name] = ep
			if s.CurrentContext == "" {
				s.CurrentContext = name
			}
			if err := config.Save(s); err != nil {
				return err
			}
			fmt.Fprintf(rootOpts.Out, "Context %q updated.\n", name)
			return nil
		},
	}

	cmd.Flags().StringVar(&opts.server, "server", "", "Server URL for this context")
	cmd.Flags().StringVar(&opts.token, "token", "", "Bearer token for this context")

	return cmd
}

func newConfigDeleteContextCmd(rootOpts *RootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "delete-context <name>",
		Short: "Delete a context entry from configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			s, err := config.Load()
			if err != nil {
				return err
			}
			if _, exists := s.Contexts[name]; !exists {
				return fmt.Errorf("context %q does not exist", name)
			}
			delete(s.Contexts, name)
			if s.CurrentContext == name {
				s.CurrentContext = ""
				for k := range s.Contexts {
					s.CurrentContext = k
					break
				}
			}
			if err := config.Save(s); err != nil {
				return err
			}
			fmt.Fprintf(rootOpts.Out, "Context %q deleted.\n", name)
			return nil
		},
	}
}
