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

type AdoptOptions struct {
	*RootOptions
}

func NewAdoptCmd(rootOpts *RootOptions) *cobra.Command {
	opts := &AdoptOptions{RootOptions: rootOpts}

	cmd := &cobra.Command{
		Use:   "adopt <resource> <name> [-f <file>]",
		Short: "Adopt discovered clusters, workspaces, or applications",
		Long: `Bring resources discovered in Engine under Kumquat management.

Clusters registered by their agent (Edge mode) wait for adoption: until then
Engine takes no heartbeat from them and schedules nothing onto them. Clusters
registered with a kubeconfig are managed from creation.

Supported resources:
  - clusters (no file required; agent-registered clusters only)
  - workspaces (requires -f with projectId)
  - applications (requires -f with workspaceId/projectId)

Examples:
  kumctl adopt cluster cluster_123
  kumctl adopt workspace ws_123 -f adopt.json
  kumctl adopt application app_123 -f adopt.json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.Run(cmd.Context(), args)
		},
	}

	return cmd
}

func (o *AdoptOptions) Run(ctx context.Context, args []string) error {
	if o.Addons {
		return fmt.Errorf("--addons is only valid for getting or updating cluster addons")
	}
	rawResource := args[0]
	name := args[1]

	canonical := resource.Canonical(rawResource)
	if canonical == "" {
		return fmt.Errorf("unsupported resource %q", rawResource)
	}

	switch canonical {
	case "clusters":
		path := "/clusters/" + url.PathEscape(name) + "/adopt"
		return o.DoRequest(ctx, http.MethodPost, path, nil, true)
	case "workspaces", "applications":
		if o.File == "" {
			return fmt.Errorf("adopt %s requires --file/-f", canonical)
		}
		body, err := os.ReadFile(o.File)
		if err != nil {
			return fmt.Errorf("failed to read file %q: %w", o.File, err)
		}
		path := "/" + canonical + "/" + url.PathEscape(name) + "/adopt-existing"
		return o.DoRequest(ctx, http.MethodPost, path, body, true)
	default:
		return fmt.Errorf("adopt is only supported for clusters, workspaces, and applications")
	}
}
