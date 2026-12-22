// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculator

import (
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// scanned is the most series that an Output looks through for a time series.
const scanned = 16

// Output is the series that calculators wrote, with the time of each under the clock of
// its calculation. The zero value is an empty Output.
type Output struct {
	fr framer.Frame
	// times holds the time series of fr, once it has more than scanned series.
	times set.Set[timePart]
}

// timePart names a time series: a clock writes the same time for one alignment.
type timePart struct {
	clock  channel.Key
	bounds telem.AlignmentBounds
}

// Frame returns the series.
func (o *Output) Frame() framer.Frame { return o.fr }

// Append adds the series of fr from raw position from on, which the last Next of c
// wrote. It leaves out a time series that o has already: calculations on one clock
// write the same time.
func (o *Output) Append(c *Calculator, fr framer.Frame, from int) {
	for i := from; i < len(fr.RawKeys()); i++ {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		key, s := fr.RawKeyAt(i), fr.RawSeriesAt(i)
		s.Clock = c.timeClock
		if uint32(key) == c.timeKey {
			key = channel.Key(c.timeClock)
			if !o.addTime(timePart{clock: key, bounds: s.AlignmentBounds()}) {
				continue
			}
		}
		o.fr = o.fr.Append(key, s)
	}
}

// addTime reports whether o has no time series for part yet, which the caller then
// adds.
func (o *Output) addTime(part timePart) bool {
	if o.times == nil && len(o.fr.RawKeys()) <= scanned {
		for key, s := range o.fr.Entries() {
			if key == part.clock && s.AlignmentBounds() == part.bounds {
				return false
			}
		}
		return true
	}
	if o.times == nil {
		o.times = make(set.Set[timePart])
		for key, s := range o.fr.Entries() {
			if channel.Key(s.Clock) == key {
				o.times.Add(timePart{clock: key, bounds: s.AlignmentBounds()})
			}
		}
	}
	if o.times.Contains(part) {
		return false
	}
	o.times.Add(part)
	return true
}
