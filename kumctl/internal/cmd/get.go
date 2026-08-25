package cmd

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/fize/kumquat/kumctl/internal/resource"
	"github.com/spf13/cobra"
)

type GetOptions struct {
	*RootOptions

	ModuleID    string
	Children    bool
	Permissions bool
	Page        int
	Size        int
}

func NewGetCmd(rootOpts *RootOptions) *cobra.Command {
	opts := &GetOptions{RootOptions: rootOpts}

	cmd := &cobra.Command{
		Use:     "get <resource> [name] [subresource]",
		Aliases: []string{"list"},
		Short:   "Display one or many resources",
		Long: `Display one or many Kumquat resources.

Supported resources:
  - modules (mod, module)
  - projects (proj, project)
  - workspaces (ws, workspace)
  - applications (app, application)
  - clusters (cl, cluster)
  - users (user)
  - roles (role)
  - operations (op, operation)
  - addons (cluster-addons)

Examples:
  # List all modules
  kumctl get modules

  # Get a specific module
  kumctl get module mod_123

  # Get children of a module
  kumctl get module mod_root children

  # List projects under a module
  kumctl get projects --module mod_root

  # Get role permissions
  kumctl get role 1 permissions

  # Get cluster addons
  kumctl get cluster kube-hub addons

  # Get async operation details
  kumctl get operation op_123`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.Run(cmd.Context(), args)
		},
	}

	cmd.Flags().StringVarP(&opts.ModuleID, "module", "m", "", "Module public ID to filter projects")
	cmd.Flags().StringVar(&opts.ModuleID, "module-id", "", "Module public ID (alias for --module)")
	cmd.Flags().BoolVar(&opts.Children, "children", false, "List module children")
	cmd.Flags().BoolVar(&opts.Permissions, "permissions", false, "List role permissions")
	cmd.Flags().IntVar(&opts.Page, "page", 0, "Page number")
	cmd.Flags().IntVar(&opts.Size, "size", 0, "Page size")

	return cmd
}

func (o *GetOptions) Run(ctx context.Context, args []string) error {
	rawResource := args[0]
	canonical := resource.Canonical(rawResource)
	if canonical == "" {
		return fmt.Errorf("unsupported resource %q", rawResource)
	}

	name := ""
	if len(args) > 1 {
		name = args[1]
	}
	subResource := ""
	if len(args) > 2 {
		subResource = args[2]
	}

	// 1. Handle subresources (either via positional argument or via legacy flags)
	if subResource == "children" || o.Children {
		if canonical != "modules" || name == "" {
			return fmt.Errorf("children subresource is only valid for 'get module <name> children'")
		}
		path := "/modules/" + url.PathEscape(name) + "/children"
		return o.DoRequest(ctx, http.MethodGet, path, nil, false)
	}

	if subResource == "permissions" || o.Permissions {
		if canonical != "roles" || name == "" {
			return fmt.Errorf("permissions subresource is only valid for 'get role <id> permissions'")
		}
		path := "/roles/" + url.PathEscape(name) + "/permissions"
		return o.DoRequest(ctx, http.MethodGet, path, nil, false)
	}

	if subResource == "addons" || o.Addons || canonical == "addons" || canonical == "cluster-addons" {
		if name == "" {
			return fmt.Errorf("cluster name/id is required to get addons")
		}
		path := "/clusters/" + url.PathEscape(name) + "/addons"
		return o.DoRequest(ctx, http.MethodGet, path, nil, false)
	}

	// 2. Single item get
	if name != "" {
		path := "/" + canonical + "/" + url.PathEscape(name)
		return o.DoRequest(ctx, http.MethodGet, path, nil, false)
	}

	// 3. List resources
	if canonical == "operations" {
		return fmt.Errorf("list is not supported for operations; use 'kumctl get operation <id>'")
	}

	path := "/" + canonical
	if canonical == "projects" && o.ModuleID != "" {
		path = "/projects/module/" + url.PathEscape(o.ModuleID)
	} else if o.ModuleID != "" {
		return fmt.Errorf("--module is only valid for listing projects")
	}

	path = AddPagination(path, o.Page, o.Size)
	return o.DoRequest(ctx, http.MethodGet, path, nil, false)
}
