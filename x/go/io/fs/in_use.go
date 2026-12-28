// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs

import "time"

const (
	inUseAttempts = 50
	inUseInterval = 20 * time.Millisecond
)

// IsInUse reports whether err comes from an open of a file that another program does
// not share. Windows shares no file or folder while a rename moves or replaces it, for
// some milliseconds. It is always false on other systems.
func IsInUse(err error) bool { return isInUse(err) }

// RetryInUse calls open until it returns an error for which IsInUse is false, or none.
// After about one second it returns the last error. So a reader waits for a program
// that has the file only for a moment, such as one that renames it or its folder.
func RetryInUse[T any](open func() (T, error)) (T, error) {
	for range inUseAttempts - 1 {
		v, err := open()
		if !IsInUse(err) {
			return v, err
		}
		time.Sleep(inUseInterval)
	}
	return open()
}
