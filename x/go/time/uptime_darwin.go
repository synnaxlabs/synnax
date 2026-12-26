// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package time

import (
	"time"

	"github.com/samber/lo"
	"golang.org/x/sys/unix"
)

// Uptime returns the time since the host started. It counts the time that the host
// slept, and a change of the wall clock or its rate does not affect it. Only two values
// of one host compare. It is safe for concurrent use.
func Uptime() time.Duration {
	var ts unix.Timespec
	// Every macOS that Go supports has this clock.
	lo.Must0(unix.ClockGettime(unix.CLOCK_MONOTONIC_RAW, &ts))
	return time.Duration(ts.Nano())
}
