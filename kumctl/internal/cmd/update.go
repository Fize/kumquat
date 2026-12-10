package cmd

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"

	"github.com/fize/kumquat/kumctl/internal/resource"
	"github.com/spf13/cobra"
)

type UpdateOptions struct {
	*RootOptions
}

func NewUpdateCmd(rootOpts *RootOptions) *cobra.Command {
	opts := &UpdateOptions{RootOptions: rootOpts}

	cmd := &cobra.Command{
		Use:   "update <resource> <name> [subresource] -f <file>",
		Short: "Update a resource from a file",
		Long: `Update an existing Kumquat resource.

Supported resources:
  - modules
  - projects
  - workspaces
  - applications
  - users
  - roles (name; the permission table with 'update role <id> permissions')
  - clusters (labels and taints of any cluster; a kubeconfig rotates the
    credentials of a cluster registered with one)
  - cluster addons

Examples:
  kumctl update module mod_123 -f module.json
  kumctl update cluster cluster_123 -f cluster.json   # {"labels":{...},"taints":[{"key","value","effect"}]}
  kumctl update cluster kube-hub addons -f addons.json
  kumctl update cluster-addons kube-hub -f addons.json
  kumctl update role role_123 permissions -f perms.json   # {"permissions":[{"resource","action","effect"}]}`,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.Run(cmd.Context(), args)
		},
	}

	return cmd
}

func (o *UpdateOptions) Run(ctx context.Context, args []string) error {
	if o.File == "" {
		return fmt.Errorf("update requires --file/-f")
	}

	rawResource := args[0]
	name := args[1]
	subResource := ""
	if len(args) > 2 {
		subResource = args[2]
	}

	if subResource != "" && subResource != "addons" && subResource != "permissions" {
		return fmt.Errorf("unsupported update subresource %q", subResource)
	}
	canonical := resource.Canonical(rawResource)
	if canonical == "" {
		return fmt.Errorf("unsupported resource %q", rawResource)
	}

	body, err := os.ReadFile(o.File)
	if err != nil {
		return fmt.Errorf("failed to read file %q: %w", o.File, err)
	}

	// 1. Cluster addons update
	if subResource == "addons" || o.Addons || canonical == "addons" || canonical == "cluster-addons" {
		if canonical != "clusters" && canonical != "addons" && canonical != "cluster-addons" {
			return fmt.Errorf("addons update is only valid for clusters")
		}
		path := "/clusters/" + url.PathEscape(name) + "/addons"
		return o.DoRequest(ctx, http.MethodPut, path, body, true)
	}

	// 2. Role permission table, replaced as a whole.
	if subResource == "permissions" {
		if canonical != "roles" {
			return fmt.Errorf("permissions update is only valid for roles")
		}
		return o.DoRequest(ctx, http.MethodPut, "/roles/"+url.PathEscape(name)+"/permissions", body, false)
	}

	// 3. Standard resource update
	validUpdate := map[string]bool{
		"users": true, "modules": true, "projects": true, "roles": true,
		"workspaces": true, "applications": true, "clusters": true,
	}
	if !validUpdate[canonical] {
		return fmt.Errorf("update is not supported for %s", canonical)
	}

	path := "/" + canonical + "/" + url.PathEscape(name)
	return o.DoRequest(ctx, http.MethodPut, path, body, true)
}
