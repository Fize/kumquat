package main

import (
	"fmt"
	"io"
	"os"

	"github.com/fize/kumquat/kumctl/internal/cmd"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out, errOut io.Writer) error {
	opts := cmd.NewRootOptions(out, errOut)
	rootCmd := cmd.NewRootCmd(opts)
	rootCmd.SetArgs(args)
	return rootCmd.Execute()
}
