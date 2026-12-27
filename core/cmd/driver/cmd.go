// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package driver provides the commands for the Drivers of a Core.
package driver

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// NewCmd returns the command that groups the commands for Drivers. cfg holds the keys
// that check the release files.
func NewCmd(cfg release.Config) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "driver",
		Short: "Manage the Driver releases that the Core gives to its Drivers",
	}
	cmd.AddCommand(newAddCmd(cfg))
	return cmd
}

func newAddCmd(cfg release.Config) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <file>...",
		Short: "Add Driver release files to a Core with no internet",
		Long: "Checks the signatures of each Driver release file and copies it to " +
			"the data directory of the Core, which gives it to its Drivers. Put the " +
			".ed25519 and .mldsa files of the release beside each file. The Core can " +
			"run. Without --data, the command uses the data directory of the Core " +
			"service, if there is one.",
		Example: "synnax driver add synnax-driver-v0.64.0-linux --data /mnt/ssd1",
		Args:    cobra.MinimumNArgs(1),
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlags(cmd.Flags())
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			start.DisablePermissionBits()
			dir, err := service.DataDir()
			if err != nil {
				return err
			}
			if _, err = os.Stat(dir); errors.Is(err, os.ErrNotExist) {
				return errors.Wrapf(
					validate.ErrValidation,
					"%s does not exist. Give the data directory of the Core with --data",
					dir,
				)
			}
			if err != nil {
				return err
			}
			var failed error
			for _, path := range args {
				file, err := add(cfg, dir, path)
				if err == nil {
					_, err = fmt.Fprintf(
						cmd.OutOrStdout(),
						"Added the Driver %s for %s.\n",
						file.Version,
						file.Platform,
					)
				}
				failed = errors.Join(failed, err)
			}
			return failed
		},
	}
	start.AddDataFlag(cmd)
	return cmd
}

// add adds the release file at path to the data directory dir. It opens the files as
// the caller, because the owner of dir may not have access to them.
func add(cfg release.Config, dir, path string) (file release.File, err error) {
	name := filepath.Base(path)
	if file, err = release.ParseName(name); err != nil || file.Product != release.Driver {
		return release.File{}, errors.Wrapf(
			release.ErrName,
			"%s is not a Driver release file. Its name must be as on the releases "+
				"page, such as synnax-driver-v0.64.0-linux",
			path,
		)
	}
	// The binary comes first, so a wrong path names the binary and not a signature.
	exts := []string{"", release.Ed25519Ext, release.MLDSAExt}
	opened := make([]*os.File, len(exts))
	for i, ext := range exts {
		f, openErr := os.Open(filepath.Clean(path + ext))
		if errors.Is(openErr, os.ErrNotExist) && ext != "" {
			return release.File{}, errors.Wrapf(
				release.ErrSignature,
				"%s is missing. Download it from the releases page to the same folder",
				path+ext,
			)
		}
		if openErr != nil {
			return release.File{}, openErr
		}
		defer func() { err = errors.Combine(err, f.Close()) }()
		opened[i] = f
	}
	src := driver.ReleaseFiles{Binary: opened[0], Ed25519: opened[1], MLDSA: opened[2]}
	return file, service.AsOwner(dir, func() error {
		dirname := filepath.Join(dir, driver.ReleasesDirname)
		return errors.Wrap(driver.AddRelease(cfg, dirname, file, src), path)
	})
}
