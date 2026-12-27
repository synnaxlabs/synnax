// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cmd

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// defaultConfigPath is empty, so the Core reads a config file on Windows only when an
// operator passes its path.
const defaultConfigPath = ""

// oldConfigPath was the default path up to 0.62, on the current drive.
const oldConfigPath = "/usr/local/synnax/config.yaml"

// checkOldConfig returns validate.ErrValidation when a file is at oldConfigPath and
// command c would have used the data or certificates folder that the file sets.
func checkOldConfig(c *cobra.Command) error {
	if c.Flags().Lookup(start.FlagData) == nil &&
		c.Flags().Lookup(cert.FlagCertsDir) == nil {
		return nil
	}
	if _, err := os.Lstat(oldConfigPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	path, err := filepath.Abs(oldConfigPath)
	if err != nil {
		return err
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"Synnax no longer reads %s by default. Check the file, copy it to a folder "+
			"that only administrators can change, delete the old file, and pass the new "+
			"path with --config. If you do not need the file, delete it",
		path,
	)
}
