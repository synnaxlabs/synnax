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
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	"github.com/synnaxlabs/synnax/pkg/installation"
)

func newFindDataCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "find-data [folder]",
		Short: "Find the data of a Core that a person started by hand",
		Long: "Prints a JSON list of the folders with the data of a Core that a person " +
			"started by hand. The folder of a Core that runs comes first, then the one " +
			"with the latest use. With a folder, the command prints what it knows about " +
			"that one. The command changes nothing. Every user can run it, and it finds " +
			"what that user can read.",
		Args:   cobra.MaximumNArgs(1),
		Hidden: true,
	}
	id := answerFlag(cmd)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		c.SilenceUsage = true
		find := func() ([]byte, error) {
			if len(args) == 0 {
				return findData(c.Context(), c.ErrOrStderr())
			}
			return lookAtData(c.Context(), args[0])
		}
		if *id != "" {
			return answerRequest(c, *id, func(*answer.Conn) ([]byte, error) {
				return find()
			})
		}
		data, err := find()
		if err != nil {
			return err
		}
		_, err = c.OutOrStdout().Write(append(data, '\n'))
		return err
	}
	return cmd
}

// findData returns the JSON list of the folders with the data of an older Core.
func findData(ctx context.Context, out io.Writer) ([]byte, error) {
	cfg, _, err := olderConfig()
	if err != nil {
		return nil, err
	}
	found, err := older.Find(ctx, out, cfg)
	if err != nil {
		return nil, err
	}
	return json.Marshal(found)
}

// lookAtData returns what this computer knows about the data in folder, as JSON.
func lookAtData(ctx context.Context, folder string) ([]byte, error) {
	cfg, _, err := olderConfig()
	if err != nil {
		return nil, err
	}
	if folder, err = filepath.Abs(folder); err != nil {
		return nil, err
	}
	found, err := older.Look(ctx, cfg, folder)
	if err != nil {
		return nil, err
	}
	return json.Marshal(found)
}

// olderConfig returns how to search this computer for an older Core, and the last state
// of the installed Core, which is nil before its first start.
func olderConfig() (older.Config, *installation.State, error) {
	cfg, err := older.System()
	if err != nil {
		return older.Config{}, nil, err
	}
	state, err := installation.ReadState(StateDir())
	if err != nil {
		return older.Config{}, nil, err
	}
	// The user cannot read the config file.
	cfg.Installed = []string{filepath.Join(ConfigDir(), "data")}
	if state != nil {
		cfg.Installed = append(cfg.Installed, state.Data)
	}
	return cfg, state, nil
}
