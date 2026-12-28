// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cmd builds the synnax command-line tool. It holds the root command, its
// flags, and the configuration that the subcommands read.
package cmd

import (
	"io/fs"
	"os"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/driver"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/purge"
	"github.com/synnaxlabs/synnax/cmd/repair"
	"github.com/synnaxlabs/synnax/cmd/restore"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/cmd/update"
	"github.com/synnaxlabs/synnax/cmd/version"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

func execute(opts start.Options) {
	if err := NewCmd(opts).Execute(); err != nil {
		os.Exit(exit.Code(err))
	}
}

// NewCmd returns the root synnax command with all of its subcommands. It binds the
// root flags to viper. The start command uses opts.
func NewCmd(opts start.Options) *cobra.Command {
	root := &cobra.Command{
		Use:   "synnax",
		Short: "The telemetry engine for operating large scale hardware systems with ease",
		Long:  "Synnax is a telemetry engine that acquires and stores data from hardware systems, sends commands to them, and processes their telemetry. It runs on edge devices for data acquisition, including on networks with intermittent connectivity, or in the cloud for high-performance analysis.",
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			pathPassed := cmd.Flags().Changed(flagConfig)
			if !pathPassed {
				if err := checkOldConfig(cmd); err != nil {
					return err
				}
			}
			return initConfig(pathPassed)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			if viper.GetBool(flagVersion) {
				return version.FPrint(cmd.OutOrStdout())
			}
			return cmd.Help()
		},
	}
	addFlags(root)
	root.AddCommand(
		version.NewCmd(),
		cert.NewCmd(service.CertsDir),
		start.NewCmd(opts),
		update.NewCmd(release.DefaultConfig),
		driver.NewCmd(release.DefaultConfig),
		purge.NewCmd(),
		repair.NewCmd(),
		restore.NewCmd(),
	)
	root.AddCommand(service.NewCmd())
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return errors.Mark(err, validate.ErrValidation)
	})
	lo.Must0(viper.BindPFlags(root.PersistentFlags()))
	lo.Must0(viper.BindPFlags(root.Flags()))
	return root
}

// initConfig reads the config file into viper, and does nothing when the path is empty.
// A missing file is an error only when the operator passed its path, since the default
// path rarely exists.
func initConfig(pathPassed bool) error {
	cfgFile := viper.GetString(flagConfig)
	viper.SetEnvPrefix("synnax")
	viper.AutomaticEnv()
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	if cfgFile == "" {
		return nil
	}
	viper.SetConfigFile(cfgFile)
	err := start.ReadConfigFile(viper.GetViper())
	if !pathPassed && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.Mark(
			errors.Wrapf(err, "failed to read config file %s", viper.ConfigFileUsed()),
			validate.ErrValidation,
		)
	}
	return nil
}
