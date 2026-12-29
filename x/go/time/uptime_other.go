// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !linux && !darwin

package time

import "time"

var started = time.Now()

// Uptime returns the time since the process started. It counts the time that the host
// slept, and a change of the wall clock or its rate does not affect it. Only two values
// of one process compare.
func Uptime() time.Duration {
	// The Go runtime reads the interrupt time of Windows, which counts sleep.
	return time.Since(started)
}
