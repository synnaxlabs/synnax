// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"math"
	"time"
)

const (
	// forecastInterval is the time between two readings of a diskForecast.
	forecastInterval = time.Minute
	// forecastReach limits a forecast: it reaches at most this many times as far ahead
	// as the fall behind it took.
	forecastReach = 4
	// maxForecast is the longest forecast.
	maxForecast = 7 * 24 * time.Hour
	// minForecastSpan and maxForecastSpan are the shortest and the longest fall that a
	// forecast goes by. A few minutes hold mostly files that come and go.
	minForecastSpan = 5 * time.Minute
	maxForecastSpan = maxForecast / forecastReach
	// roundTripSpan is how far back a fall looks for a low before it, and that low for
	// the free space before it. It covers a cleanup that deletes each hour.
	roundTripSpan = 90 * time.Minute
)

// diskReading is the free space at a time.
type diskReading struct {
	at   time.Time
	free uint64
	// from is the free space from which a fall since this reading counts.
	from uint64
}

// diskForecast tells when a disk is full by how its free space fell. One sudden drop
// gives no forecast, and neither do files that a cleanup deletes each hour, after the
// first hours.
type diskForecast struct {
	// readings holds one reading a minute, the oldest first.
	readings []diskReading
}

// add takes the newest reading, and returns false when the last one is too new for it.
func (f *diskForecast) add(r diskReading) bool {
	last := len(f.readings) - 1
	if last >= 0 && r.at.Sub(f.readings[last].at) < forecastInterval {
		return false
	}
	f.readings = append(f.readings, r)
	f.readings[len(f.readings)-1].from = f.fallsFrom()
	old := 0
	for r.at.Sub(f.readings[old].at) > maxForecastSpan {
		old++
	}
	f.readings = f.readings[old:]
	return true
}

// fallsFrom returns the free space from which a fall since the last reading counts: the
// lowest just before it when the disk made a round trip, from about as free as now to
// that low and back, and else that of the last reading. So a fall that only takes the
// room that a cleanup gave back does not count. A disk that stayed low until a delete
// made room made no round trip.
func (f *diskForecast) fallsFrom() uint64 {
	last := len(f.readings) - 1
	now, low := f.readings[last], last
	for i := last; i >= 0 && now.at.Sub(f.readings[i].at) <= roundTripSpan; i-- {
		if f.readings[i].free < f.readings[low].free {
			low = i
		}
	}
	lowest := f.readings[low]
	// About as free as now: at most a quarter of the rise is missing.
	before := now.free - (now.free-lowest.free)/4
	for i := low; i >= 0 && lowest.at.Sub(f.readings[i].at) <= roundTripSpan; i-- {
		if f.readings[i].free >= before {
			return lowest.free
		}
	}
	return now.free
}

// fullIn returns the shortest time in which a fall until the last reading takes the
// free space to reserve, and how long the longest of these falls took. It returns false
// when no fall tells. It needs a reading, and the last one above reserve.
func (f *diskForecast) fullIn(reserve uint64) (left, over time.Duration, ok bool) {
	now := f.readings[len(f.readings)-1]
	for i, r := range f.readings {
		span := now.at.Sub(r.at)
		if span < minForecastSpan {
			break
		}
		if r.from <= now.free {
			continue
		}
		rate := float64(r.from-now.free) / float64(span)
		until := float64(now.free-reserve) / rate
		if until >= float64(forecastReach*span) || !f.keepsFalling(i) {
			continue
		}
		if !ok || time.Duration(until) < left {
			left = time.Duration(until)
		}
		over, ok = max(over, span), true
	}
	return left, over, ok
}

// keepsFalling reports whether the free space fell all along from the reading at index
// start to the last one: in each quarter by at least half of the mean. A quarter counts
// by its lowest reading, as single readings of a cleanup can line up like a fall.
func (f *diskForecast) keepsFalling(start int) bool {
	const quarters = 4
	var (
		last  = len(f.readings) - 1
		free  = f.readings[start].from
		least = (free - f.readings[last].free) / (2 * quarters)
		next  = start
	)
	for quarter := 1; quarter <= quarters; quarter++ {
		lowest := uint64(math.MaxUint64)
		for end := start + quarter*(last-start)/quarters; next <= end; next++ {
			lowest = min(lowest, f.readings[next].free)
		}
		if lowest >= free || free-lowest < least {
			return false
		}
		free = lowest
	}
	return true
}
