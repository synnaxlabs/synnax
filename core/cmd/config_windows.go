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
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// defaultConfigPath is empty, because Windows has no folder for a config file that all
// users share and only administrators can change.
const defaultConfigPath = ""

// oldConfigPath was the default path up to 0.62. It is on the current drive, where
// every user can create it.
const oldConfigPath = "/usr/local/synnax/config.yaml"

// checkOldConfig returns validate.ErrValidation when a file is at oldConfigPath and
// command c would take its settings from there up to 0.62. Other commands ignore the
// file, so it cannot keep an administrator from a stop of the service.
func checkOldConfig(c *cobra.Command) error {
	switch c.CommandPath() {
	case "synnax start", "synnax cert ca", "synnax cert node", "synnax service install":
	default:
		return nil
	}
	if _, err := os.Lstat(oldConfigPath); err != nil {
		return errors.Skip(err, os.ErrNotExist)
	}
	path, err := filepath.Abs(oldConfigPath)
	if err != nil {
		return err
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"Synnax no longer reads %s by default, because other users of this computer "+
			"can change it. Check what is in the file. To use it, pass its path with "+
			"--config. If you do not need it, delete it",
		path,
	)
}
