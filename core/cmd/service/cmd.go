// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import "github.com/spf13/cobra"

func runStart(c *cobra.Command, _ []string) error {
	c.SilenceUsage = true
	if err := startAndWait(c.Context(), c.OutOrStdout()); err != nil {
		return err
	}
	c.Printf("%s started.\n", name)
	return nil
}

func runStop(c *cobra.Command, _ []string) error {
	c.SilenceUsage = true
	if err := Stop(); err != nil {
		return err
	}
	c.Printf("%s stopped.\n", name)
	return nil
}

func runRestart(c *cobra.Command, _ []string) error {
	c.SilenceUsage = true
	if err := restart(c.Context(), c.OutOrStdout()); err != nil {
		return err
	}
	c.Printf("%s restarted.\n", name)
	return nil
}

func runStatus(c *cobra.Command, _ []string) error {
	c.SilenceUsage = true
	info, err := status()
	if err != nil {
		return err
	}
	c.SetOut(c.OutOrStdout()) // The print methods of Cobra default to stderr.
	FormatStatus(c, info)
	return nil
}
