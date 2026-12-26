// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package time

import "time"

const (
	// maxDrift is the most that the clocks of two hosts differ in rate, as a fraction.
	maxDrift = 1e-3
	// delayWindow is the time over which a Delay keeps its fastest message. It keeps
	// that of the window before too.
	delayWindow = 30 * time.Second
)

// Delay measures how much longer each message of a stream took than the fastest recent
// one, from the Uptime of the sender and of the receiver. It never compares the two
// clocks, only how their difference changes. It cannot see the usual delay of the
// stream, or a delay that lasts longer than a minute, so its result can be too low. The
// zero value is ready for the first message. A Delay is not safe for concurrent use.
type Delay struct {
	observed bool
	// last is when the sender sent the newest message.
	last time.Duration
	// opened is when the sender sent the first message of the window.
	opened time.Duration
	// current and previous are the smallest offsets of the window and the one before.
	current, previous time.Duration
}

// Observe takes the Uptime of the sender when it sent a message, and that of the
// receiver when the message arrived. It returns the extra delay of the message, which
// is never negative.
func (d *Delay) Observe(sent, received time.Duration) time.Duration {
	offset := received - sent
	if !d.observed {
		*d = Delay{
			observed: true,
			last:     sent,
			opened:   sent,
			current:  offset,
			previous: offset,
		}
		return 0
	}
	// The smallest offset rises with time, so that drift does not age a message that
	// follows a quiet spell.
	drift := time.Duration(maxDrift * float64(max(sent-d.last, 0)))
	d.last = max(d.last, sent)
	d.current += drift
	d.previous += drift
	// The time of the sender ends a window, since a stalled link does not advance it. A
	// sender whose clock stopped, such as a paused virtual machine, then looks late
	// only
	// until its old offsets leave.
	if sent-d.opened >= delayWindow {
		d.previous, d.current, d.opened = d.current, offset, sent
	}
	d.current = min(d.current, offset)
	return max(offset-min(d.current, d.previous), 0)
}
