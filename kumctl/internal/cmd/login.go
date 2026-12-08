package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/fize/kumquat/kumctl/internal/config"
	"github.com/spf13/cobra"
)

type LoginOptions struct {
	*RootOptions

	Username string
	Password string
}

func NewLoginCmd(rootOpts *RootOptions) *cobra.Command {
	opts := &LoginOptions{RootOptions: rootOpts}

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Authenticate with Kumquat API and store credentials",
		Args:  cobra.NoArgs,
		Long: `Authenticate with the Kumquat platform and store the returned token in config.

Examples:
  kumctl login --username admin --password secret
  kumctl login -f credentials.json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.Run(cmd.Context())
		},
	}

	cmd.Flags().StringVar(&opts.Username, "username", "", "Username for login")
	cmd.Flags().StringVar(&opts.Password, "password", "", "Password for login")

	return cmd
}

func (o *LoginOptions) Run(ctx context.Context) error {
	if o.Addons {
		return fmt.Errorf("--addons is only valid for getting or updating cluster addons")
	}
	if o.File != "" && (o.Username != "" || o.Password != "") {
		return fmt.Errorf("use either --file or --username and --password for login")
	}
	var body []byte
	var err error

	if o.File != "" {
		body, err = os.ReadFile(o.File)
		if err != nil {
			return fmt.Errorf("failed to read credentials file: %w", err)
		}
	} else if o.Username != "" && o.Password != "" {
		body, err = json.Marshal(map[string]string{
			"username": o.Username,
			"password": o.Password,
		})
		if err != nil {
			return err
		}
	} else {
		return fmt.Errorf("login requires --username and --password, or --file/-f")
	}

	server, _ := config.ResolveEndpoint(o.Settings, o.Context, o.Server, "")
	cli, err := o.GetClient()
	if err != nil {
		return err
	}

	env, err := cli.Do(ctx, http.MethodPost, "/auth/login", body, "")
	if err != nil {
		return fmt.Errorf("login failed: %w", err)
	}

	// Try extracting token from response data
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(env.Data, &resp); err != nil || resp.Token == "" {
		return fmt.Errorf("login response did not contain a valid token")
	}
	// Update configuration
	if o.Settings == nil {
		o.Settings = &config.Settings{Contexts: make(map[string]config.Endpoint)}
	}
	ctxName := o.Context
	if ctxName == "" {
		ctxName = o.Settings.CurrentContext
	}
	if ctxName == "" {
		ctxName = "default"
	}
	if o.Settings.Contexts == nil {
		o.Settings.Contexts = make(map[string]config.Endpoint)
	}
	o.Settings.CurrentContext = ctxName
	o.Settings.Contexts[ctxName] = config.Endpoint{
		Server: server,
		Token:  resp.Token,
	}
	if saveErr := config.Save(o.Settings); saveErr != nil {
		return fmt.Errorf("failed to save login context: %w", saveErr)
	}
	fmt.Fprintf(o.ErrOut, "Logged in successfully to context %q (%s)\n", ctxName, server)

	return o.Print(env.Data)
}
