package cmd

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/fize/kumquat/kumctl/internal/resource"
	"github.com/spf13/cobra"
)

type GetOptions struct {
	*RootOptions

	ModuleID    string
	ResourceID  string
	State       string
	Kind        string
	Action      string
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
  kumctl get role role_0a1b2c permissions

  # Get cluster addons
  kumctl get cluster kube-hub addons

  # List async operations, optionally for one resource
  kumctl get operations --resource-id workspace_0a1b2c

  # List failed application operations
  kumctl get operations --state failed --kind application

  # List the desired revisions of an application or workspace
  kumctl get app application_0a1b2c revisions

  # Get async operation details
  kumctl get operation op_123`,
		Args: cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.Run(cmd.Context(), args)
		},
	}

	cmd.Flags().StringVarP(&opts.ModuleID, "module", "m", "", "Module public ID to filter projects")
	cmd.Flags().StringVar(&opts.ModuleID, "module-id", "", "Module public ID (alias for --module)")
	cmd.Flags().StringVar(&opts.ResourceID, "resource-id", "", "Resource public ID to filter operations")
	cmd.Flags().StringVar(&opts.State, "state", "", "Operation state to filter by (pending, running, retrying, succeeded, failed)")
	cmd.Flags().StringVar(&opts.Kind, "kind", "", "Resource kind to filter operations by (workspace, application, cluster)")
	cmd.Flags().StringVar(&opts.Action, "action", "", "Operation action to filter by, such as scale or rollback")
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

	if subResource != "" && subResource != "children" && subResource != "permissions" && subResource != "addons" && subResource != "revisions" {
		return fmt.Errorf("unsupported get subresource %q", subResource)
	}
	selected := subResource
	for _, flag := range []struct {
		enabled bool
		name    string
	}{{o.Children, "children"}, {o.Permissions, "permissions"}, {o.Addons, "addons"}} {
		if flag.enabled {
			if selected != "" && selected != flag.name {
				return fmt.Errorf("conflicting subresources %q and %q", selected, flag.name)
			}
			selected = flag.name
		}
	}
	if canonical == "addons" || canonical == "cluster-addons" {
		if selected != "" && selected != "addons" {
			return fmt.Errorf("conflicting addons subresource")
		}
		selected = "addons"
	}
	if o.ModuleID != "" && (canonical != "projects" || name != "" || selected != "") {
		return fmt.Errorf("--module is only valid for listing projects")
	}
	if (o.ResourceID != "" || o.State != "" || o.Kind != "" || o.Action != "") && (canonical != "operations" || name != "" || selected != "") {
		return fmt.Errorf("--resource-id, --state, --kind and --action are only valid for listing operations")
	}
	if (o.Page != 0 || o.Size != 0) && (name != "" || (selected != "" && selected != "revisions")) {
		return fmt.Errorf("pagination is only valid for listing resources")
	}
	if o.Page < 0 || o.Size < 0 {
		return fmt.Errorf("pagination values must not be negative")
	}
	// 1. Handle validated subresources.
	if selected == "children" {
		if canonical != "modules" || name == "" {
			return fmt.Errorf("children subresource is only valid for 'get module <name> children'")
		}
		path := "/modules/" + url.PathEscape(name) + "/children"
		return o.DoRequest(ctx, http.MethodGet, path, nil, false)
	}

	if selected == "permissions" {
		if canonical != "roles" || name == "" {
			return fmt.Errorf("permissions subresource is only valid for 'get role <id> permissions'")
		}
		path := "/roles/" + url.PathEscape(name) + "/permissions"
		return o.DoRequest(ctx, http.MethodGet, path, nil, false)
	}

	if selected == "revisions" {
		if (canonical != "applications" && canonical != "workspaces") || name == "" {
			return fmt.Errorf("revisions subresource is only valid for 'get <application|workspace> <id> revisions'")
		}
		path := AddPagination("/"+canonical+"/"+url.PathEscape(name)+"/revisions", o.Page, o.Size)
		return o.DoRequest(ctx, http.MethodGet, path, nil, false)
	}

	if selected == "addons" {
		if canonical != "clusters" && canonical != "addons" && canonical != "cluster-addons" {
			return fmt.Errorf("addons subresource is only valid for clusters")
		}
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
	path := "/" + canonical
	if canonical == "projects" && o.ModuleID != "" {
		path = "/projects/module/" + url.PathEscape(o.ModuleID)
	} else if o.ModuleID != "" {
		return fmt.Errorf("--module is only valid for listing projects")
	}

	path = AddPagination(path, o.Page, o.Size)
	filters := url.Values{}
	for key, value := range map[string]string{"resourceId": o.ResourceID, "state": o.State, "kind": o.Kind, "action": o.Action} {
		if value != "" {
			filters.Set(key, value)
		}
	}
	if encoded := filters.Encode(); encoded != "" {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + encoded
	}
	return o.DoRequest(ctx, http.MethodGet, path, nil, false)
}
