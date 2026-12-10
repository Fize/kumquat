package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/fize/kumquat/kumctl/internal/resource"
	"github.com/spf13/cobra"
)

type CreateOptions struct {
	*RootOptions
}

func NewCreateCmd(rootOpts *RootOptions) *cobra.Command {
	opts := &CreateOptions{RootOptions: rootOpts}

	cmd := &cobra.Command{
		Use:   "create [resource] -f <file>",
		Short: "Create a resource from a file",
		Args:  cobra.MaximumNArgs(1),
		Long: `Create a Kumquat resource from a JSON file.

Supported resources:
  - modules
  - projects
  - workspaces
  - applications
  - users
  - clusters (register a remote cluster with its kubeconfig)

Examples:
  kumctl create modules -f module.json
  kumctl create -f application.json
  kumctl create clusters -f cluster.json   # {"name","kubeconfig","labels","taints"}`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.Run(cmd.Context(), args)
		},
	}

	return cmd
}

func (o *CreateOptions) Run(ctx context.Context, args []string) error {
	if o.Addons {
		return fmt.Errorf("--addons is only valid for getting or updating cluster addons")
	}
	if o.File == "" {
		return fmt.Errorf("create requires --file/-f")
	}

	body, err := os.ReadFile(o.File)
	if err != nil {
		return fmt.Errorf("failed to read file %q: %w", o.File, err)
	}

	targetResource := ""
	if len(args) > 0 {
		targetResource = resource.Canonical(args[0])
	} else {
		// Infer from JSON if possible
		var meta struct {
			Kind     string `json:"kind"`
			Resource string `json:"resource"`
		}
		if err := json.Unmarshal(body, &meta); err == nil {
			if meta.Kind != "" {
				targetResource = resource.Canonical(meta.Kind)
			} else if meta.Resource != "" {
				targetResource = resource.Canonical(meta.Resource)
			}
		}
	}

	if targetResource == "" {
		return fmt.Errorf("resource type is required (e.g. 'kumctl create modules -f file.json')")
	}

	validCreate := map[string]bool{
		"users": true, "modules": true, "projects": true, "roles": true,
		"workspaces": true, "applications": true, "clusters": true,
	}
	if !validCreate[targetResource] {
		return fmt.Errorf("create is not supported for %s", targetResource)
	}

	path := "/" + targetResource
	return o.DoRequest(ctx, http.MethodPost, path, body, true)
}
