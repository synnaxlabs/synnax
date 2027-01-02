// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import "time"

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
)

// diskReading is the free space at a time.
type diskReading struct {
	at   time.Time
	free uint64
}

// diskForecast tells when a disk is full by how its free space fell. One sudden drop
// gives no forecast, and neither do files that a cleanup deletes each hour while they
// are small against the free space.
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
	old := 0
	for r.at.Sub(f.readings[old].at) > maxForecastSpan {
		old++
	}
	f.readings = f.readings[old:]
	return true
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
		if r.free <= now.free {
			continue
		}
		rate := float64(r.free-now.free) / float64(span)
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
// from to the last one: by at least half of the mean in each quarter.
func (f *diskForecast) keepsFalling(from int) bool {
	const quarters = 4
	var (
		last  = len(f.readings) - 1
		free  = f.readings[from].free
		least = (free - f.readings[last].free) / (2 * quarters)
	)
	for quarter := 1; quarter <= quarters; quarter++ {
		next := f.readings[from+quarter*(last-from)/quarters].free
		if next >= free || free-next < least {
			return false
		}
		free = next
	}
	return true
}
