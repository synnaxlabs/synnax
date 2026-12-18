// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package instrumentation

import "github.com/spf13/cobra"

// Flag names used for configuring instrumentation.
const (
	FlagVerbose           = "verbose"
	FlagDebug             = "debug"
	FlagLogFilePath       = "log-file-path"
	FlagLogFileMaxSize    = "log-file-max-size"
	FlagLogFileMaxBackups = "log-file-max-backups"
	FlagLogFileMaxAge     = "log-file-max-age"
	FlagLogFileCompress   = "log-file-compress"
)

// AddFlags adds the instrumentation flags to the given command.
func AddFlags(cmd *cobra.Command) {
	cmd.Flags().BoolP(FlagVerbose, "v", false, "Log at the debug level")
	cmd.Flags().Bool(
		FlagDebug,
		false,
		"Serve profiling routes with no login, use development logging, and turn "+
			"on debug logs in the embedded Driver. Do not use it in production",
	)
	cmd.Flags().String(
		FlagLogFilePath,
		"",
		"Log file path. When empty, the Core logs only to standard output",
	)
	cmd.Flags().Int(FlagLogFileMaxSize, 50, "Maximum size of log file in MB")
	cmd.Flags().Int(FlagLogFileMaxBackups, 5, "Maximum number of log files to keep")
	cmd.Flags().Int(FlagLogFileMaxAge, 30, "Maximum age of log files in days")
	cmd.Flags().Bool(FlagLogFileCompress, false, "Compress log files")
}
