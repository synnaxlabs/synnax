// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package update

import (
	"context"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/update/internal/updater"
	"github.com/synnaxlabs/x/errors"
)

// packageTimeout is how long the installer package follows an update. macOS kills the
// scripts of a package after ten minutes.
const packageTimeout = 8 * time.Minute

// customize adds the command that the installer package of macOS starts.
func customize(group *cobra.Command) {
	var window bool
	cmd := &cobra.Command{
		Use:    "from-package",
		Short:  "Update the Core service to this Core, for the macOS installer package",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(c *cobra.Command, _ []string) error {
			c.SilenceUsage = true
			if err := service.CheckHold(); err != nil {
				return err
			}
			inst, err := lookup(true)
			if err != nil {
				return err
			}
			exe, err := os.Executable()
			if err != nil {
				return errors.Wrap(err, "failed to get executable path")
			}
			w := c.OutOrStdout()
			u := newUpdater(w, inst, updater.Config{})
			if err = updateFromPath(
				c,
				u,
				updateFlags{file: exe, whenIdle: true},
			); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(c.Context(), packageTimeout)
			defer cancel()
			err = u.HandOver(ctx, service.RequestResume)
			if !errors.Is(err, updater.ErrNotWaiting) {
				return err
			}
			// The service has this version already, but it can be stopped.
			if err = service.Launch(c.Context(), w); err != nil && window {
				c.PrintErrln("Warning:", err)
				return nil
			}
			return err
		},
	}
	cmd.Flags().BoolVar(
		&window,
		"window",
		false,
		"Leave a Core that does not start to the management tool, which opens next",
	)
	group.AddCommand(cmd)
}
