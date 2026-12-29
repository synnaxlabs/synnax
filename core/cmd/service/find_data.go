// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package service

import (
	"context"
	"encoding/json/v2"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	"github.com/synnaxlabs/synnax/pkg/installation"
)

func newFindDataCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "find-data",
		Short: "Find the data of a Core that a person started by hand",
		Long: "Prints a JSON list of the folders with the data of a Core that a person " +
			"started by hand. The folder of a Core that runs comes first, then the one " +
			"with the latest use. The command changes nothing. Every user can run it, " +
			"and it finds what that user can read.",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(c *cobra.Command, _ []string) error {
			c.SilenceUsage = true
			data, err := findData(c.Context(), c.ErrOrStderr())
			if err != nil {
				return err
			}
			_, err = c.OutOrStdout().Write(append(data, '\n'))
			return err
		},
	}
	answerData(cmd, func() ([]byte, error) {
		return findData(cmd.Context(), cmd.ErrOrStderr())
	})
	return cmd
}

// findData returns the JSON list of the folders with the data of an older Core.
func findData(ctx context.Context, out io.Writer) ([]byte, error) {
	cfg, err := older.System()
	if err != nil {
		return nil, err
	}
	state, err := installation.ReadState(StateDir())
	if err != nil {
		return nil, err
	}
	// The user cannot read the config file. The state is not there before the first
	// start.
	cfg.Installed = []string{filepath.Join(ConfigDir(), "data")}
	if state != nil {
		cfg.Installed = append(cfg.Installed, state.Data)
	}
	found, err := older.Find(ctx, out, cfg)
	if err != nil {
		return nil, err
	}
	return json.Marshal(found)
}
