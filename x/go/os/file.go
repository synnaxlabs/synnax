// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package os adds file checks and a standard I/O stream to the os package of the
// standard library.
package os

import "os"

// FileExists returns whether a file exists at the given path. It returns
// (true, nil) if the file exists, (false, nil) if it does not exist, and
// (false, err) for any other error (e.g. permission denied).
func FileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}
