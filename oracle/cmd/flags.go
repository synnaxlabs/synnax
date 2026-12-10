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
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/x/errors"
)

// bindFlags binds the flags of cmd to viper, so environment variables can set them.
func bindFlags(cmd *cobra.Command) error {
	if err := viper.BindPFlags(cmd.PersistentFlags()); err != nil {
		return errors.Wrap(err, "bind persistent flags")
	}
	return errors.Wrap(viper.BindPFlags(cmd.Flags()), "bind flags")
}
