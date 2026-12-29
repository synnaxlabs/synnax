// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"os"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
)

func requireAdministrator() error {
	if os.Geteuid() != 0 {
		return errors.New("run this command as root")
	}
	return nil
}

// supportFileNote says who can run the support-file command.
const supportFileNote = " Run the command as root."

// answerData does nothing on Linux, which has no management tool.
func answerData(*cobra.Command, func() ([]byte, error)) {}

// supportSources returns where the support file finds the files of the Core, which only
// root can read.
func supportSources(info StatusInfo) (installation.SupportFileConfig, error) {
	if err := requireAdministrator(); err != nil {
		return installation.SupportFileConfig{}, err
	}
	cfg := installation.SupportFileConfig{
		ConfigPath: info.ConfigPath,
		Data:       info.DataDir,
		ReadLog: func(limit int) ([]byte, error) {
			return readLog(info.LogFile, limit)
		},
	}
	if info.LogFile != "" {
		cfg.CrashLogPath = filepath.Join(
			filepath.Dir(info.LogFile),
			installation.CrashLogFile,
		)
	}
	return cfg, nil
}

// maxJournalLines is how much of the journal readLog asks for. The entries in 10 MB of
// log are fewer.
const maxJournalLines = 200_000

// readLog returns the end of the log in the file at path, or in the journal of the
// service when path is empty, up to limit bytes.
func readLog(path string, limit int) ([]byte, error) {
	if path != "" {
		return installation.ReadLog(path, limit)
	}
	out, err := run(
		"journalctl",
		"--unit", name,
		"--lines", strconv.Itoa(maxJournalLines),
		"--output", "short-iso",
		"--no-pager",
	)
	return installation.LastLines([]byte(out), limit), err
}
