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

	"golang.org/x/sys/unix"
)

// Uptime returns the time since the host started. It counts the time that the host
// slept, and a change of the wall clock or its rate does not affect it. Only two values
// of one host compare. It returns zero when the host cannot tell.
func Uptime() time.Duration {
	// The raw clock ignores the rate changes of NTP but stops in a sleep. The other two
	// differ by the time slept. In this order, a pause between two reads still gives a
	// time within the call.
	raw, ok := read(unix.CLOCK_MONOTONIC_RAW)
	if !ok {
		return 0
	}
	awake, ok := read(unix.CLOCK_MONOTONIC)
	if !ok {
		return 0
	}
	total, ok := read(unix.CLOCK_BOOTTIME)
	if !ok {
		return 0
	}
	return raw + total - awake
}

func read(clock int32) (time.Duration, bool) {
	var ts unix.Timespec
	if err := unix.ClockGettime(clock, &ts); err != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
