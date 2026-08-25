package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

func NewAuthCmd(rootOpts *RootOptions) *cobra.Command {
	loginCmd := NewLoginCmd(rootOpts)

	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Authentication operations",
		Long:  "Authentication operations. Note that register, me, and change-password are restricted to the web console.",
	}

	cmd.AddCommand(loginCmd)

	for _, op := range []string{"register", "me", "change-password"} {
		excludedOp := op
		cmd.AddCommand(&cobra.Command{
			Use:   excludedOp,
			Short: fmt.Sprintf("Unsupported operation (%s)", excludedOp),
			RunE: func(cmd *cobra.Command, args []string) error {
				return fmt.Errorf("kumctl does not expose auth/%s", excludedOp)
			},
		})
	}

	return cmd
}
