package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/fize/kumquat/kumctl/internal/resource"
	"github.com/spf13/cobra"
)

// applicationPath resolves "app <id>" style arguments to the application's
// API path; the resource word is optional.
func applicationPath(args []string) (string, error) {
	id := args[len(args)-1]
	if len(args) == 2 && resource.Canonical(args[0]) != "applications" {
		return "", fmt.Errorf("only applications support this; got %q", args[0])
	}
	return "/applications/" + url.PathEscape(id), nil
}

func NewScaleCmd(opts *RootOptions) *cobra.Command {
	var replicas int32
	cmd := &cobra.Command{
		Use:   "scale [application] <id> --replicas <n>",
		Short: "Set the replica count of an application",
		Long: `Set the replica count of a Deployment, StatefulSet or ReplicaSet application.
The change is a new desired revision; roll back to undo it.

Examples:
  kumctl scale app application_123 --replicas 3 --wait`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("replicas") {
				return fmt.Errorf("--replicas is required")
			}
			path, err := applicationPath(args)
			if err != nil {
				return err
			}
			body, _ := json.Marshal(map[string]int32{"replicas": replicas})
			return opts.DoRequest(cmd.Context(), http.MethodPost, path+"/scale", body, true)
		},
	}
	cmd.Flags().Int32Var(&replicas, "replicas", 0, "Desired number of replicas")
	return cmd
}

func NewRestartCmd(opts *RootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "restart [application] <id>",
		Short: "Restart every pod of an application once",
		Long: `Restart every pod of an application once, as a rolling restart on every
cluster it runs on.

Examples:
  kumctl restart app application_123`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := applicationPath(args)
			if err != nil {
				return err
			}
			return opts.DoRequest(cmd.Context(), http.MethodPost, path+"/restart", nil, true)
		},
	}
}

func NewRolloutCmd(opts *RootOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rollout",
		Short: "Control the progressive rollout of an application",
		Long: `Control the progressive rollout (canary or blue-green) of an application.

  pause    hold the rollout at its current step on every cluster
  resume   continue a paused rollout
  promote  approve the step the clusters wait at

Examples:
  kumctl rollout pause app application_123
  kumctl rollout promote application_123 --wait`,
	}
	for _, action := range []struct{ name, short string }{
		{"pause", "Hold the rollout at its current step"},
		{"resume", "Continue a paused rollout"},
		{"promote", "Approve the step the clusters wait at"},
	} {
		action := action
		cmd.AddCommand(&cobra.Command{
			Use:   action.name + " [application] <id>",
			Short: action.short,
			Args:  cobra.RangeArgs(1, 2),
			RunE: func(cmd *cobra.Command, args []string) error {
				path, err := applicationPath(args)
				if err != nil {
					return err
				}
				return opts.DoRequest(cmd.Context(), http.MethodPost, path+"/rollout/"+action.name, nil, true)
			},
		})
	}
	return cmd
}

func NewRollbackCmd(opts *RootOptions) *cobra.Command {
	var revision uint64
	cmd := &cobra.Command{
		Use:   "rollback <application|workspace> <id> --to-revision <n>",
		Short: "Restore an earlier desired revision",
		Long: `Make an earlier revision's desired state the next revision. List the revisions
with 'kumctl get <application|workspace> <id> revisions'.

Examples:
  kumctl rollback app application_123 --to-revision 4 --wait`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			canonical := resource.Canonical(args[0])
			if canonical != "applications" && canonical != "workspaces" {
				return fmt.Errorf("rollback is only supported for applications and workspaces")
			}
			if revision == 0 {
				return fmt.Errorf("--to-revision is required")
			}
			body, _ := json.Marshal(map[string]uint64{"revision": revision})
			return opts.DoRequest(cmd.Context(), http.MethodPost, "/"+canonical+"/"+url.PathEscape(args[1])+"/rollback", body, true)
		},
	}
	cmd.Flags().Uint64Var(&revision, "to-revision", 0, "Revision to restore")
	return cmd
}

func NewRetryCmd(opts *RootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "retry [operation] <id>",
		Short: "Queue a failed operation again",
		Long: `Queue a failed operation again. Only the resource's latest revision can be
retried; to undo later changes, use rollback. Operations cannot be cancelled.

Examples:
  kumctl retry op_123 --wait`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 2 && resource.Canonical(args[0]) != "operations" {
				return fmt.Errorf("retry is only supported for operations")
			}
			return opts.DoRequest(cmd.Context(), http.MethodPost, "/operations/"+url.PathEscape(args[len(args)-1])+"/retry", nil, true)
		},
	}
}

func NewUserCmd(opts *RootOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "Manage user accounts",
		Long: `Manage user accounts.

Examples:
  kumctl user disable user_123
  kumctl user enable user_123
  echo 'n3w-secret' | kumctl user reset-password user_123 --password-stdin`,
	}
	for _, action := range []struct{ name, short string }{
		{"disable", "Disable a user: sign-in and existing tokens stop working"},
		{"enable", "Enable a disabled user"},
	} {
		action := action
		cmd.AddCommand(&cobra.Command{
			Use:   action.name + " <id>",
			Short: action.short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return opts.DoRequest(cmd.Context(), http.MethodPost, "/users/"+url.PathEscape(args[0])+"/"+action.name, nil, false)
			},
		})
	}
	var fromStdin bool
	reset := &cobra.Command{
		Use:   "reset-password <id>",
		Short: "Set a new password for another user",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !fromStdin {
				return fmt.Errorf("pass the new password on stdin with --password-stdin; it is never taken as an argument")
			}
			password, err := readSecret(cmd.InOrStdin())
			if err != nil {
				return err
			}
			body, _ := json.Marshal(map[string]string{"newPassword": password})
			return opts.DoRequest(cmd.Context(), http.MethodPost, "/users/"+url.PathEscape(args[0])+"/reset-password", body, false)
		},
	}
	reset.Flags().BoolVar(&fromStdin, "password-stdin", false, "Read the new password from stdin")
	cmd.AddCommand(reset)
	return cmd
}

func readSecret(in io.Reader) (string, error) {
	if in == nil {
		in = os.Stdin
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	secret := strings.TrimRight(line, "\r\n")
	if secret == "" {
		return "", fmt.Errorf("no password on stdin")
	}
	return secret, nil
}
