// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cmd provides the command-line interface for Oracle.
package cmd

import (
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/x/errors"
)

// newRootCmd creates a fresh command tree. This is the primary entry point for both
// production use and testing. Each call returns an isolated tree with its own flag
// state, so tests can run in parallel without interference.
func newRootCmd() (*cobra.Command, error) {
	rootCmd := &cobra.Command{
		Use:   "oracle",
		Short: "Schema-first code generation for Synnax",
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
		// Execute prints each error once, so cobra prints nothing.
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	rootCmd.Version = "dev"
	configureRootFlags(rootCmd)
	if err := bindFlags(rootCmd); err != nil {
		return nil, err
	}
	cobra.OnInitialize(initConfig)

	migrateCmd := newMigrateCmd()

	rootCmd.AddCommand(
		newCheckCmd(),
		newFmtCmd(),
		newLSPCmd(),
		migrateCmd,
		newSurfaceCmd(),
		newSyncCmd(),
	)
	return rootCmd, nil
}

// Execute runs the root command with args, writes its output to stdout and stderr, and
// returns the process exit code. A command that fails with a gate failure returns that
// gate's code (e.g. 12 for generated drift in `oracle check`). Every other failure
// writes its error to stderr and returns 1.
func Execute(args []string, stdout, stderr io.Writer) int {
	root, err := newRootCmd()
	if err == nil {
		root.SetArgs(args)
		root.SetOut(stdout)
		root.SetErr(stderr)
		err = root.Execute()
	}
	if err == nil {
		return 0
	}
	// A gate failure's report is already on stdout.
	if ec, ok := errors.AsType[*exitCodeError](err); ok {
		return ec.code
	}
	p := &printer{out: stdout, errOut: stderr}
	p.fail(err.Error())
	return 1
}

// runE adapts run to a cobra RunE that gives run a printer on the command's output
// streams. It returns the error of run, or else the first write error.
func runE(
	run func(*cobra.Command, *printer, []string) error,
) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		p := &printer{out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr()}
		return errors.Combine(run(cmd, p, args), p.err)
	}
}

func initConfig() {
	viper.SetEnvPrefix("oracle")
	viper.AutomaticEnv()
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_", ".", "_"))
}
