package cmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	api "github.com/fize/kumquat/kumctl/internal/client"
	"github.com/fize/kumquat/kumctl/internal/config"
	"github.com/fize/kumquat/kumctl/internal/output"
	"github.com/spf13/cobra"
)

type RootOptions struct {
	Server         string
	Token          string
	Context        string
	Output         string
	Wait           bool
	Timeout        time.Duration
	IdempotencyKey string
	Verbose        bool
	File           string
	Addons         bool

	configErr error
	Settings  *config.Settings
	Out       io.Writer
	ErrOut    io.Writer
}

func NewRootOptions(out, errOut io.Writer) *RootOptions {
	if out == nil {
		out = os.Stdout
	}
	if errOut == nil {
		errOut = os.Stderr
	}
	s, err := config.Load()
	return &RootOptions{
		Settings:  s,
		configErr: err,
		Timeout:   2 * time.Minute,
		Out:       out,
		ErrOut:    errOut,
	}
}

func (o *RootOptions) GetClient() (*api.Client, error) {
	if o.configErr != nil {
		return nil, o.configErr
	}
	selected := o.Context
	if selected == "" && o.Settings != nil {
		selected = o.Settings.CurrentContext
	}
	if selected != "" {
		if o.Settings == nil {
			return nil, fmt.Errorf("context %q does not exist", selected)
		}
		if _, ok := o.Settings.Contexts[selected]; !ok {
			return nil, fmt.Errorf("context %q does not exist", selected)
		}
	}
	server, token := config.ResolveEndpoint(o.Settings, o.Context, o.Server, o.Token)
	return api.New(server, token), nil
}

func (o *RootOptions) EnsureIdempotencyKey() string {
	if o.IdempotencyKey != "" {
		return o.IdempotencyKey
	}
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "kumctl-" + hex.EncodeToString(b)
}

func (o *RootOptions) DoRequest(ctx context.Context, method, path string, body []byte, mutation bool) error {
	cli, err := o.GetClient()
	if err != nil {
		return err
	}
	key := ""
	if mutation {
		key = o.EnsureIdempotencyKey()
	}

	if o.Verbose {
		fmt.Fprintf(o.ErrOut, ">>> %s %s (Key: %s)\n", method, path, key)
		if len(body) > 0 {
			fmt.Fprintf(o.ErrOut, ">>> Body: %s\n", string(body))
		}
	}

	env, err := cli.Do(ctx, method, path, body, key)
	if err != nil {
		return err
	}

	result := env.Data
	if o.Wait && mutation {
		var op api.Operation
		if err := json.Unmarshal(env.Data, &op); err == nil && op.ID != "" && op.State != "" {
			if o.Verbose {
				fmt.Fprintf(o.ErrOut, ">>> Waiting for operation %s (state: %s)...\n", op.ID, op.State)
			}
			waitCtx, cancel := context.WithTimeout(ctx, o.Timeout)
			defer cancel()
			done, err := cli.Wait(waitCtx, op.ID, 500*time.Millisecond)
			if err != nil {
				return err
			}
			result, _ = json.Marshal(done)
		}
	}

	resourcePath, _, _ := strings.Cut(path, "?")
	parts := strings.Split(strings.Trim(resourcePath, "/"), "/")
	resource := parts[0]
	if len(parts) == 3 && ((resource == "roles" && parts[2] == "permissions") ||
		(resource == "clusters" && parts[2] == "addons") || parts[2] == "revisions") {
		resource = parts[2]
	}
	return o.print(result, resource)
}

func (o *RootOptions) Print(data []byte) error {
	return o.print(data, "")
}

func (o *RootOptions) print(data []byte, resource string) error {
	format := o.Output
	if format == "" {
		format = "table"
		if f, ok := o.Out.(*os.File); ok {
			if stat, err := f.Stat(); err == nil && (stat.Mode()&os.ModeCharDevice) == 0 {
				format = "json"
			}
		}
	}
	if resource == "" {
		return output.Print(o.Out, format, data)
	}
	return output.PrintResource(o.Out, format, resource, data)
}

func AddPagination(path string, page, size int) string {
	query := url.Values{}
	if page > 0 {
		query.Set("page", fmt.Sprintf("%d", page))
	}
	if size > 0 {
		query.Set("size", fmt.Sprintf("%d", size))
	}
	if encoded := query.Encode(); encoded != "" {
		return path + "?" + encoded
	}
	return path
}

func NewRootCmd(opts *RootOptions) *cobra.Command {
	if opts == nil {
		opts = NewRootOptions(os.Stdout, os.Stderr)
	}

	cmd := &cobra.Command{
		Use:           "kumctl",
		Short:         "Kumquat CLI for multi-cluster application management",
		Long:          "kumctl is the command line interface for managing Kumquat platform resources.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	cmd.SetOut(opts.Out)
	cmd.SetErr(opts.ErrOut)

	flags := cmd.PersistentFlags()
	flags.StringVarP(&opts.Server, "server", "s", "", "Kumquat API base URL (env: KUMQUAT_API_URL)")
	flags.StringVarP(&opts.Token, "token", "t", "", "Bearer token for authentication (env: KUMQUAT_TOKEN)")
	flags.StringVar(&opts.Context, "context", "", "Configured context name")
	flags.StringVarP(&opts.Output, "output", "o", "", "Output format (table, json; defaults to table in terminal and json when piped)")
	flags.BoolVarP(&opts.Wait, "wait", "w", false, "Wait for asynchronous operation completion")
	flags.DurationVar(&opts.Timeout, "timeout", 2*time.Minute, "Timeout for operation polling")
	flags.StringVar(&opts.IdempotencyKey, "idempotency-key", "", "Mutation idempotency key")
	flags.BoolVarP(&opts.Verbose, "verbose", "v", false, "Enable verbose HTTP request/response debugging")
	flags.StringVarP(&opts.File, "file", "f", "", "Filename containing JSON input payload")
	flags.BoolVar(&opts.Addons, "addons", false, "Operate on cluster addons")

	cmd.AddCommand(
		NewGetCmd(opts),
		NewCreateCmd(opts),
		NewUpdateCmd(opts),
		NewDeleteCmd(opts),
		NewAdoptCmd(opts),
		NewScaleCmd(opts),
		NewRestartCmd(opts),
		NewRolloutCmd(opts),
		NewRollbackCmd(opts),
		NewRetryCmd(opts),
		NewUserCmd(opts),
		NewLoginCmd(opts),
		NewAuthCmd(opts),
		NewConfigCmd(opts),
		NewVersionCmd(opts),
	)

	return cmd
}
