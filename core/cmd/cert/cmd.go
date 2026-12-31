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
	"cmp"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/value"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
)

// NewCmd returns the command that generates self-signed certificates, with its ca,
// node, and code subcommands. serviceDir returns the certificate directory of the Core
// service, or an empty string when there is none.
func NewCmd(serviceDir func() (string, error)) *cobra.Command {
	group := &cobra.Command{
		Use:   "cert",
		Short: "Generate self-signed certificates for a Synnax Core",
		Long: `Generate self-signed certificates for a Synnax Core.
See each sub-command's help for details on how to use them.`,
		Args: cobra.NoArgs,
	}
	group.AddCommand(newCACmd(), newNodeCmd(), newCodeCmd(serviceDir))
	return group
}

// bindFlags gives viper the flags of the command, and returns an error when one of them
// has a value of another type.
func bindFlags(cmd *cobra.Command, _ []string) error {
	if err := viper.BindPFlags(cmd.Flags()); err != nil {
		return err
	}
	return value.CheckAll(cmd.Flags())
}

func newCACmd() *cobra.Command {
	caCmd := &cobra.Command{
		Use:     "ca",
		Short:   "Generate a self-signed CA certificate",
		Long:    "Generate a self-signed CA certificate.",
		Args:    cobra.NoArgs,
		PreRunE: bindFlags,
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			cmd.SilenceUsage = true
			ins, closeLog, err := instrumentation.Configure()
			if err != nil {
				return err
			}
			defer func() { err = errors.Combine(err, closeLog()) }()
			cfg := BuildCertFactoryConfig(viper.GetViper(), ins)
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
	AddFlags(caCmd)
	return caCmd
}

func newNodeCmd() *cobra.Command {
	nodeCmd := &cobra.Command{
		Use:     "node",
		Short:   "Generate a self-signed node certificate",
		Long:    "Generate a self-signed node certificate.",
		Args:    cobra.MinimumNArgs(1),
		PreRunE: bindFlags,
		RunE: func(cmd *cobra.Command, hosts []string) (err error) {
			cmd.SilenceUsage = true
			ins, closeLog, err := instrumentation.Configure()
			if err != nil {
				return err
			}
			defer func() { err = errors.Combine(err, closeLog()) }()
			cfg := BuildCertFactoryConfig(viper.GetViper(), ins)
			if err = CheckDir(cfg.LoaderConfig); err != nil {
				return err
			}
			cfg.Hosts = make([]string, len(hosts))
			for i, h := range hosts {
				addr, err := net.Parse(h)
				if err != nil {
					return err
				}
				if err := addr.Validate(); err != nil {
					return errors.Wrapf(err, "invalid host %q", h)
				}
				cfg.Hosts[i] = addr.Host
			}
			factory, err := cert.NewFactory(cfg)
			if err != nil {
				return err
			}
			return factory.CreateNodePair()
		},
	}
	AddFlags(nodeCmd)
	return nodeCmd
}

func newCodeCmd(serviceDir func() (string, error)) *cobra.Command {
	codeCmd := &cobra.Command{
		Use:   "code",
		Short: "Show the code of the CA certificate",
		Long: "Show the code of the CA certificate. When the Console connects to this " +
			"Core for the first time, it shows the code that it got. If both codes " +
			"are the same, the Console reached this Core. Without --certs-dir, the " +
			"command reads the certificates of the Core service, if there is one.",
		Args: cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlags(cmd.Flags())
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			cfg := BuildLoaderConfig(viper.GetViper(), alamos.Instrumentation{})
			if !viper.IsSet(FlagCertsDir) {
				dir, err := serviceDir()
				if err != nil {
					return err
				}
				cfg.CertsDir = cmp.Or(dir, cfg.CertsDir)
			}
			code, err := readCode(cfg)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), code)
			return err
		},
	}
	AddFlags(codeCmd)
	return codeCmd
}

// readCode returns the code of the CA certificate in the certificates folder.
func readCode(cfg cert.LoaderConfig) (string, error) {
	l, err := cert.NewLoader(cfg)
	if err != nil {
		return "", err
	}
	cas, err := l.LoadCAs()
	if err != nil {
		return "", errors.Wrap(err, "failed to read the CA certificate")
	}
	if len(cas) == 0 {
		return "", errors.New("the CA certificate file holds no certificate")
	}
	return cert.Code(cert.Fingerprint(cas[0]))
}
