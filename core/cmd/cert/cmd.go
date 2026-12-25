// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cert

import (
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
)

// NewCmd returns the command that generates self-signed certificates, with its ca and
// node subcommands.
func NewCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "cert",
		Short: "Generate self-signed certificates for a Synnax Core",
		Long: `Generate self-signed certificates for a Synnax Core.
See each sub-command's help for details on how to use them.`,
		Args: cobra.NoArgs,
	}
	caCmd, nodeCmd := newCACmd(), newNodeCmd()
	AddFlags(caCmd)
	AddFlags(nodeCmd)
	group.AddCommand(caCmd, nodeCmd)
	return group
}

func newCACmd() *cobra.Command {
	return &cobra.Command{
		Use:   "ca",
		Short: "Generate a self-signed CA certificate",
		Long:  "Generate a self-signed CA certificate.",
		Args:  cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlags(cmd.Flags())
		},
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			cmd.SilenceUsage = true
			ins, closeLog, err := instrumentation.Configure()
			if err != nil {
				return err
			}
			defer func() { err = errors.Combine(err, closeLog()) }()
			cfg := BuildCertFactoryConfig(ins)
			if err = CheckDir(cfg.LoaderConfig); err != nil {
				return err
			}
			factory, err := cert.NewFactory(cfg)
			if err != nil {
				return err
			}
			return factory.CreateCAPair()
		},
	}
}

func newNodeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "node",
		Short: "Generate a self-signed node certificate",
		Long:  "Generate a self-signed node certificate.",
		Args:  cobra.MinimumNArgs(1),
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlags(cmd.Flags())
		},
		RunE: func(cmd *cobra.Command, hosts []string) (err error) {
			cmd.SilenceUsage = true
			ins, closeLog, err := instrumentation.Configure()
			if err != nil {
				return err
			}
			defer func() { err = errors.Combine(err, closeLog()) }()
			cfg := BuildCertFactoryConfig(ins)
			if err = CheckDir(cfg.LoaderConfig); err != nil {
				return err
			}
			if cfg.Hosts, err = parseHosts(hosts); err != nil {
				return err
			}
			factory, err := cert.NewFactory(cfg)
			if err != nil {
				return err
			}
			return factory.CreateNodePair()
		},
	}
}

// parseHosts returns the host of each address in args.
func parseHosts(args []string) ([]string, error) {
	hosts := make([]string, len(args))
	for i, h := range args {
		addr, err := net.Parse(h)
		if err != nil {
			return nil, err
		}
		if err := addr.Validate(); err != nil {
			return nil, errors.Wrapf(err, "invalid host %q", h)
		}
		hosts[i] = addr.Host
	}
	return hosts, nil
}
