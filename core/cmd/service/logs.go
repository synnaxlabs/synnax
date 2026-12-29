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
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/installation"
)

// ANSI color codes for log levels.
const (
	colorReset   = "\033[0m"
	colorYellow  = "\033[33m"
	colorRed     = "\033[31m"
	colorBoldRed = "\033[1;31m"
)

// importantLogLevels are the levels that a person must see, with their colors.
var importantLogLevels = map[installation.LogLevel]string{
	installation.LogLevelWarn:  colorYellow,
	installation.LogLevelError: colorRed,
	installation.LogLevelFatal: colorBoldRed,
}

// readRecentLogs returns the last warnings and errors of the log at path, up to limit
// of them, as lines for a terminal.
func readRecentLogs(path string, limit int) ([]string, error) {
	log, err := installation.ReadLog(path, installation.MaxLogCopy)
	if err != nil {
		return nil, err
	}
	entries := lo.Filter(
		installation.ParseLog(log),
		func(e installation.LogEntry, _ int) bool {
			return importantLogLevels[e.Level] != ""
		},
	)
	return lo.Map(
		entries[max(0, len(entries)-limit):],
		func(e installation.LogEntry, _ int) string {
			message := e.Message
			if e.Error != nil {
				message += ": " + *e.Error
			}
			return e.Time.Time().Local().Format(time.DateTime) + " " +
				importantLogLevels[e.Level] + strings.ToUpper(string(e.Level)) +
				colorReset + " " + message
		},
	), nil
}
