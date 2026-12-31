// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package relay

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/telem"
)

// buffer holds the responses between the relay and a streamer, and what the relay
// dropped because they were full. The relay's mu guards each field but the two Go
// channels, which the streamer receives from.
type buffer struct {
	responses chan Response
	// missed receives a value for each recorded drop. It holds one value, so drops that
	// the streamer has not seen yet share one value.
	missed chan struct{}
	// err is why responses closed: nil when another streamer replaced this one. The
	// streamer may read it once responses close.
	err error
	// dropping is true from the first dropped response until responses empties.
	dropping bool
	// sent counts the responses that the relay has put in responses.
	sent uint64
	// drops holds the drops since the last takeDrops, oldest first, with one entry for
	// each run of drops with no response put in responses between them.
	drops []drop
}

// drop is a run of dropped responses.
type drop struct {
	// due is the number of responses put in responses before the run.
	due uint64
	// ranges holds the time range of each channel's dropped samples.
	ranges map[channel.Key]telem.TimeRange
}

func newBuffer(size int) buffer {
	return buffer{
		responses: make(chan Response, size),
		missed:    make(chan struct{}, 1),
	}
}

// push puts res in responses. When they are full, it drops res, and records the drop
// when record is true. It returns true for the first drop since they were last empty.
func (b *buffer) push(res Response, record bool) bool {
	if len(b.responses) == 0 {
		b.dropping = false
	}
	select {
	case b.responses <- res:
		b.sent++
		return false
	default:
	}
	if record {
		b.recordDrop(res)
	}
	first := !b.dropping
	b.dropping = true
	return first
}

// recordDrop adds a dropped response to the drops and signals missed.
func (b *buffer) recordDrop(res Response) {
	if n := len(b.drops); n == 0 || b.drops[n-1].due != b.sent {
		b.drops = append(b.drops, drop{
			due:    b.sent,
			ranges: make(map[channel.Key]telem.TimeRange),
		})
	}
	ranges := b.drops[len(b.drops)-1].ranges
	for key, series := range res.Frame.Entries() {
		if series.Len() > 0 {
			addRange(ranges, key, series.TimeRange)
		}
	}
	select {
	case b.missed <- struct{}{}:
	default:
	}
}

// takeDrops removes and returns the drops whose buffered responses are among the first
// received responses. It takes a signal still pending on missed when it removes drops.
// pending reports whether drops remain.
func (b *buffer) takeDrops(received uint64) (due []drop, pending bool) {
	n := 0
	for n < len(b.drops) && b.drops[n].due <= received {
		n++
	}
	if n > 0 {
		select {
		case <-b.missed:
		default:
		}
		due = slices.Clone(b.drops[:n])
		b.drops = slices.Delete(b.drops, 0, n)
	}
	return due, len(b.drops) > 0
}

// close ends the responses with err as the reason.
func (b *buffer) close(err error) {
	b.err = err
	close(b.responses)
}

// addRange adds tr to the range of key in ranges. A zero range stays zero, since part
// of the samples have no known time.
func addRange(
	ranges map[channel.Key]telem.TimeRange,
	key channel.Key,
	tr telem.TimeRange,
) {
	held, ok := ranges[key]
	switch {
	case !ok:
		ranges[key] = tr
	case held.IsZero() || tr.IsZero():
		ranges[key] = telem.TimeRange{}
	default:
		ranges[key] = held.Union(tr)
	}
}
