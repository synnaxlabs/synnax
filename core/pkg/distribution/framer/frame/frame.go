// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package frame defines the distribution layer frame: a map of channel keys to
// telemetry series.
package frame

import (
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Frame is a record that maps channel keys to telemetry series. It wraps the base
// telem.Frame type with channel.Key as the key type.
type Frame struct{ telem.Frame[channel.Key] }

// Append adds a new key-series pair to the frame and returns the updated frame. The key
// must be a valid channel.Key and the series must be a valid telem.Series.
func (f Frame) Append(key channel.Key, series telem.Series) Frame {
	return Frame{f.Frame.Append(key, series)}
}

// NewUnary creates a new frame containing a single key-series pair. This is useful for
// creating frames with a single channel's data.
func NewUnary(key channel.Key, series telem.Series) Frame {
	return Frame{telem.UnaryFrame(key, series)}
}

// NewMulti creates a new frame containing multiple key-series pairs. The keys and
// series slices must be of equal length, or NewMulti will panic.
func NewMulti(keys []channel.Key, series []telem.Series) Frame {
	return Frame{telem.MultiFrame(keys, series)}
}

// Alloc allocates a new frame with a capacity that can hold up to the specified number
// of series before a re-allocation, This is useful for pre-allocating frames when the
// expected number of series is known.
func Alloc(capacity int) Frame { return Frame{telem.AllocFrame[channel.Key](capacity)} }

// SplitFree splits the frame into the series of channels that have storage and the
// series of free channels.
func (f Frame) SplitFree() (stored, free Frame) {
	for key, series := range f.Entries() {
		if key.Free() {
			free = free.Append(key, series)
		} else {
			stored = stored.Append(key, series)
		}
	}
	return stored, free
}

// Extend appends the keys and series from another frame to this frame.
func (f Frame) Extend(frame Frame) Frame { return Frame{f.Frame.Extend(frame.Frame)} }

// ToStorage converts the frame to the storage layer frame format. This is used when
// persisting the frame to storage.
func (f Frame) ToStorage() cesium.Frame {
	return f.UnsafeReinterpretKeysAs[cesium.ChannelKey]()
}

// KeepKeys returns a new frame containing only the series for the keys in the given
// set. The original frame is not modified.
func (f Frame) KeepKeys(keys set.Set[channel.Key]) Frame {
	return Frame{Frame: f.Frame.KeepKeys(keys)}
}

// KeepTimed returns a new frame containing only the series of keys and the time series
// that they name as their clock, unless untimed holds their key. The original frame is
// not modified.
func (f Frame) KeepTimed(keys, untimed set.Set[channel.Key]) Frame {
	return Frame{Frame: f.Frame.KeepTimed(keys, untimed)}
}

func (f Frame) ExcludeKeys(keys channel.Keys) Frame {
	return Frame{Frame: f.Frame.ExcludeKeys(keys)}
}

// ShallowCopy creates a shallow copy of the frame. The keys and series slices are
// copied, but the series data itself is not duplicated.
func (f Frame) ShallowCopy() Frame {
	return Frame{Frame: f.Frame.ShallowCopy()}
}

// Merge combines multiple frames into a single frame in one allocation.
func Merge(frames []Frame) Frame {
	switch len(frames) {
	case 0:
		return Frame{}
	case 1:
		return frames[0]
	}
	count := 0
	for _, frame := range frames {
		count += frame.Count()
	}
	f := Alloc(count)
	for _, frame := range frames {
		f = f.Extend(frame)
	}
	return f
}

// NewFromStorage creates a new distribution layer frame from a storage layer frame.
func NewFromStorage(frame cesium.Frame) Frame {
	return Frame{frame.UnsafeReinterpretKeysAs[channel.Key]()}
}
