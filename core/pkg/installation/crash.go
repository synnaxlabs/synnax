// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"os"
	"path/filepath"
	"runtime/debug"

	"github.com/synnaxlabs/x/errors"
)

// CrashLogFile is the name of the crash log, which stands beside the log of the Core.
const CrashLogFile = "crash.log"

// maxCrashLogSize is the size at which a crash log starts again empty.
const maxCrashLogSize = 10 << 20

// OpenCrashLog makes a crash of this process append its text to the file at path, which
// it creates if it does not exist. The text also goes to standard error.
//
// On Unix, only the user of this process can read a new file. On Windows, its folder
// sets who can read it, and OpenCrashLog replaces a file that an account other than
// SYSTEM, the local Administrators group, and the user of this process owns.
func OpenCrashLog(path string) (err error) {
	if err = removeForeign(path); err != nil {
		return err
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	info, err := os.Stat(path)
	if errors.Skip(err, os.ErrNotExist) != nil {
		return err
	}
	if err == nil && info.Size() > maxCrashLogSize {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(filepath.Clean(path), flags, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	return debug.SetCrashOutput(f, debug.CrashOptions{})
}
