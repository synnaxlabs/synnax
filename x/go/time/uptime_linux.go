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
// of one host compare. It takes microseconds, so read it once per message. It is safe
// for concurrent use.
func Uptime() time.Duration {
	// The raw clock ignores the rate changes of NTP but stops in a sleep. The other two
	// differ by the time slept. In this order, a pause between two reads still gives a
	// time within the call.
	raw := read(unix.CLOCK_MONOTONIC_RAW)
	awake := read(unix.CLOCK_MONOTONIC)
	total := read(unix.CLOCK_BOOTTIME)
	return raw + total - awake
}

func read(clock int32) time.Duration {
	var ts unix.Timespec
	// Every kernel that Go supports has the clocks above.
	lo.Must0(unix.ClockGettime(clock, &ts))
	return time.Duration(ts.Nano())
}
