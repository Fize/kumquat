package cmd

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/fize/kumquat/kumctl/internal/resource"
	"github.com/spf13/cobra"
)

type DeleteOptions struct {
	*RootOptions
}

func NewDeleteCmd(rootOpts *RootOptions) *cobra.Command {
	opts := &DeleteOptions{RootOptions: rootOpts}

	cmd := &cobra.Command{
		Use:   "delete <resource> <name>",
		Short: "Delete a resource by name or ID",
		Long: `Delete a Kumquat resource by name or ID.

Supported resources:
  - modules
  - projects
  - workspaces
  - applications
  - users
  - clusters: a cluster registered with a kubeconfig once no application is
    placed on it; an Edge cluster once its agent is stopped (no longer
    Ready). The Engine host cluster is not deleted here.

Examples:
  kumctl delete module mod_123
  kumctl delete application app_456`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.Run(cmd.Context(), args)
		},
	}

	return cmd
}

func (o *DeleteOptions) Run(ctx context.Context, args []string) error {
	if o.Addons {
		return fmt.Errorf("--addons is only valid for getting or updating cluster addons")
	}
	rawResource := args[0]
	name := args[1]

	canonical := resource.Canonical(rawResource)
	if canonical == "" {
		return fmt.Errorf("unsupported resource %q", rawResource)
	}

	validDelete := map[string]bool{
		"users": true, "modules": true, "projects": true, "roles": true,
		"workspaces": true, "applications": true, "clusters": true,
	}
	if !validDelete[canonical] {
		return fmt.Errorf("delete is not supported for %s", canonical)
	}

	path := "/" + canonical + "/" + url.PathEscape(name)
	return o.DoRequest(ctx, http.MethodDelete, path, nil, true)
}
