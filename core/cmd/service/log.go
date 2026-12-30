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
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/service/internal/logtext"
	"github.com/synnaxlabs/synnax/pkg/installation"
)

func newLogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Print the recent log of the Core service",
		Long: "Prints the last 10 MB of the log of the Core as text, oldest entry " +
			"first, without the secrets of the config file. Every user can run the " +
			"command.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			c.SilenceUsage = true
			log, err := recentLog()
			if err != nil {
				return err
			}
			_, err = c.OutOrStdout().Write(log)
			return err
		},
	}
	answerData(cmd, recentLog)
	return cmd
}

// recentLog returns the end of the log of the Core service as text.
func recentLog() ([]byte, error) {
	copies, err := installation.FindCopies(StateDir())
	if err != nil {
		return nil, err
	}
	return logtext.Read(copies.Log)
}
