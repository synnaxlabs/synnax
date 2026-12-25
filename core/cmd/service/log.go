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
	"strings"

	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
)

func newLogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Print the recent log of the Core service",
		Long: "Prints the last 10 MB of the log of the Core as text, oldest entry " +
			"first. Run the command as an administrator.",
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

// recentLog returns the end of the log of the Core service as text, one entry in each
// line.
func recentLog() ([]byte, error) {
	if err := requireAdministrator(); err != nil {
		return nil, err
	}
	info, err := status()
	if err != nil {
		return nil, err
	}
	if info.ConfigError != nil {
		return nil, info.ConfigError
	}
	if info.LogFile == "" {
		return nil, errors.New("the config file of the Core names no log file")
	}
	log, err := readLog(info.LogFile, installation.MaxLogCopy)
	if err != nil {
		return nil, err
	}
	var text strings.Builder
	for _, entry := range installation.ParseLog(log) {
		text.WriteString(formatEntry(entry))
	}
	if text.Len() == 0 {
		return nil, errors.New("the log of the Core is empty")
	}
	return []byte(text.String()), nil
}

// formatEntry returns e as one line with the local time, and its distance from UTC.
func formatEntry(e installation.LogEntry) string {
	words := []string{
		e.Time.Time().Local().Format("2006-01-02T15:04:05.000Z07:00"),
		strings.ToUpper(string(e.Level)),
	}
	if e.Logger != "" {
		words = append(words, e.Logger)
	}
	words = append(words, e.Message)
	if e.Error != nil {
		words = append(words, "error="+*e.Error)
	}
	if e.Fields != nil {
		words = append(words, *e.Fields)
	}
	return strings.Join(words, " ") + "\n"
}
