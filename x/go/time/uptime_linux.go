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
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// maxReadingAge is how long a reading serves. The kernel can change the rate of the
	// monotonic clock by up to a tenth, so a reading is wrong by at most 10 ms.
	maxReadingAge = 100 * time.Millisecond
	// maxWallShift is the most that the wall clock moves against the monotonic clock
	// before a reading ends.
	maxWallShift = time.Millisecond
)

// reading is an uptime and when it was read.
type reading struct {
	at     time.Time
	uptime time.Duration
}

// newest saves the system calls of a read, which take microseconds on some hosts.
var newest atomic.Pointer[reading]

// Uptime returns the time since the host started. It counts the time that the host
// slept, and a change of the wall clock or its rate does not affect it. Only two values
// of one host compare, and a later value can be up to 10 ms lower. It returns zero when
// the host cannot tell. It is safe for concurrent use.
func Uptime() time.Duration {
	now := time.Now()
	if last := newest.Load(); last != nil {
		elapsed := now.Sub(last.at)
		// A sleep moves the wall clock and not the monotonic one.
		shift := now.Round(0).Sub(last.at.Round(0)) - elapsed
		if elapsed < maxReadingAge && shift.Abs() < maxWallShift {
			return last.uptime + elapsed
		}
	}
	uptime := readUptime()
	if uptime != 0 {
		newest.Store(&reading{at: now, uptime: uptime})
	}
	return uptime
}

func readUptime() time.Duration {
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
