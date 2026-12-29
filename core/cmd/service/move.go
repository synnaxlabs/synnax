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
	"io"
	"path/filepath"
	"unicode/utf8"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/cmd/service/internal/move"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// flagResume makes the move command do the move that waits.
	flagResume = "resume"
	flagCancel = "cancel"
)

// moveArgs are the arguments of the process that does the move that waits.
var moveArgs = []string{"service", "move", "--" + flagResume}

// maxPath is the most bytes that the management tool can send for a path. The longest
// path of Windows is 32767 characters, but no person picks a folder near that.
const maxPath = 4096

func newMoveCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "move <folder>",
		Short: "Move the data of the Core service to another folder",
		Long: "Moves the data of the Core to a new or an empty folder, such as one on " +
			"another disk. Only administrators can open the folder then.\n\n" +
			"The command checks the folder and returns. The Core works on while its " +
			"data is copied, which can take hours for much data. It then stops for the " +
			"last part of the copy, which takes seconds for most Cores and longer for " +
			"one that records many fast channels, and starts with the new folder. A " +
			"stop with --hold stays on. `synnax service status` shows the progress. " +
			"When the Core cannot use the new folder, it goes back to the old one.\n\n" +
			"The old folder stays. Delete it when you no longer need it. With --cancel, " +
			"the command gives up a move that still copies, and removes the copy.",
		Example: moveExample,
		Args:    cobra.MaximumNArgs(1),
	}
	cmd.Flags().Bool(flagResume, false, "Do the move that waits")
	lo.Must0(cmd.Flags().MarkHidden(flagResume))
	cmd.Flags().Bool(flagCancel, false, "Give up a move that copies the data")
	cmd.MarkFlagsMutuallyExclusive(flagResume, flagCancel)
	AnswerTool(cmd, runMove)
	return cmd
}

func runMove(c *cobra.Command, args []string, tool io.Reader) error {
	resume, err := c.Flags().GetBool(flagResume)
	if err != nil {
		return err
	}
	if resume {
		c.SilenceUsage = true
		if err = requireAdministrator(); err != nil {
			return err
		}
		return resumeMove(c.Context())
	}
	cancel, err := c.Flags().GetBool(flagCancel)
	if err != nil {
		return err
	}
	if cancel {
		if len(args) > 0 {
			return validate.Errorf("--%s takes no folder", flagCancel)
		}
		c.SilenceUsage = true
		if err = requireAdministrator(); err != nil {
			return err
		}
		if err = move.Cancel(c.Context(), moveConfig()); err != nil {
			return err
		}
		c.Println("Canceled the move. The Core uses the folder that it had.")
		return nil
	}
	var to string
	switch {
	case tool != nil:
		if to, err = readPath(tool); err != nil {
			return err
		}
	case len(args) == 1:
		// A person in a terminal can mean a folder beside the one they are in.
		if to, err = filepath.Abs(args[0]); err != nil {
			return err
		}
	default:
		return validate.Errorf("the command needs the new folder")
	}
	c.SilenceUsage = true
	if err = moveData(c.Context(), c.OutOrStderr(), to); err != nil {
		return err
	}
	c.Printf(
		"Moving the data to %s. The Core works on until the last part. `synnax service "+
			"status` shows the progress.\n",
		to,
	)
	return nil
}

// readPath reads the path that the management tool sends.
func readPath(tool io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(tool, maxPath+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxPath {
		return "", validate.Errorf("the path of the folder is too long")
	}
	if len(data) == 0 || !utf8.Valid(data) {
		return "", validate.Errorf("the path of the folder is not valid")
	}
	return string(data), nil
}

// moveData starts a move of the data to the folder at path to, and returns once another
// process does it.
func moveData(ctx context.Context, w io.Writer, to string) error {
	from, err := prepareMove(w)
	if err != nil {
		return err
	}
	cfg := moveConfig()
	if err := move.Request(cfg, from, to); err != nil {
		return err
	}
	if err := startMove(); err != nil {
		return errors.Combine(err, move.Withdraw(cfg))
	}
	return move.Await(ctx, cfg)
}

// prepareMove checks that the Core service can change its data folder, and returns the
// one that it has.
func prepareMove(w io.Writer) (from string, err error) {
	if err = requireAdministrator(); err != nil {
		return "", err
	}
	if err = requireInstalled(); err != nil {
		return "", err
	}
	// The save makes the file a file of the administrators, so another account must not
	// own it before.
	if err = prepareConfig(w, ConfigPath()); err != nil {
		return "", err
	}
	info := readConfigInfo(ConfigPath())
	if info.ConfigError != nil {
		return "", info.ConfigError
	}
	if !filepath.IsAbs(info.DataDir) {
		return "", errors.Newf(
			"%s does not name the full path of the data folder",
			ConfigPath(),
		)
	}
	return info.DataDir, nil
}

// endMove cancels a move of the data before an uninstall. The process of the move would
// otherwise copy on, and change the config file at its end.
func endMove(ctx context.Context) error {
	return errors.Wrap(
		errors.Skip(move.Cancel(ctx, moveConfig()), move.ErrNotMoving),
		"failed to cancel the move of the data. Uninstall again once it ended",
	)
}

func moveConfig() move.Config {
	return move.Config{
		StateDir:   StateDir(),
		ConfigPath: ConfigPath(),
		Save:       saveConfig,
		Stop:       Stop,
		Off:        core().Off,
		Start: func(ctx context.Context) error {
			return launch.Start(ctx, io.Discard, launchConfig())
		},
	}
}
