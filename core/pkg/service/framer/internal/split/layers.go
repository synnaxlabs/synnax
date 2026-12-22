// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package split

import (
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Layers cuts a frame into frames that hold one series of each channel, with a limited
// number of samples. A calculation takes one series of each input per cycle, so its
// join must not pass the stamps of a second series before that series arrives.
type Layers struct {
	// most is the most samples of a series in a layer.
	most int
	// whole is the frame when it is one layer.
	whole framer.Frame
	// loose holds the series without a stamp for each sample, until the first layer.
	loose  framer.Frame
	queues []queue
	// next is where the next layer ends: the start of the second series of any channel
	// that is left, or the stamp of the first sample past most of a first one. It is
	// telem.TimeStampMax when the next layer holds all that is left.
	next telem.TimeStamp
	done bool
}

// queue holds the series of a channel that no layer holds yet.
type queue struct {
	key    channel.Key
	pieces []piece
}

// piece is what is left of a series, from the sample at position from of its times on.
type piece struct {
	series, times telem.Series
	from          int
	// start is the earliest start of the series and the ones after it in the queue.
	start telem.TimeStamp
}

// NewLayers returns the layers of the series in fr of the channels in keys, and of
// their clocks, with at most most samples of each series in a layer. Samples with one
// stamp stay together, past most too. A frame in which none of these channels has two
// series, or a series of more than most samples, is one layer, whole.
func NewLayers(fr framer.Frame, keys set.Set[channel.Key], most int) *Layers {
	clocks := make(set.Set[channel.Key])
	for key, s := range fr.Entries() {
		if keys.Contains(key) && s.Clock != 0 {
			clocks.Add(channel.Key(s.Clock))
		}
	}
	l := &Layers{most: most, next: telem.TimeStampMax}
	seen := make(map[channel.Key]int, len(keys)+len(clocks))
	for key, s := range fr.Entries() {
		if !keys.Contains(key) && !clocks.Contains(key) {
			continue
		}
		if seen[key]++; seen[key] > 1 {
			l.next = min(l.next, s.TimeRange.Start)
		}
		if clocks.Contains(key) && int(s.Len()) > most {
			l.next = min(l.next, s.ValueAt[telem.TimeStamp](most))
		}
	}
	if l.next == telem.TimeStampMax {
		l.whole = fr
		return l
	}
	places, times := make(map[channel.Key]int, len(seen)), fr.Times()
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) || seen[key] == 0 {
			continue
		}
		s := fr.RawSeriesAt(i)
		if !timed(s, times[i]) {
			l.loose = l.loose.Append(key, s)
			continue
		}
		at, ok := places[key]
		if !ok {
			at = len(l.queues)
			places[key] = at
			l.queues = append(l.queues, queue{
				key:    key,
				pieces: make([]piece, 0, seen[key]),
			})
		}
		q := &l.queues[at]
		q.pieces = append(q.pieces, piece{
			series: s,
			times:  times[i],
			start:  s.TimeRange.Start,
		})
	}
	for _, q := range l.queues {
		for i := len(q.pieces) - 2; i >= 0; i-- {
			q.pieces[i].start = min(q.pieces[i].start, q.pieces[i+1].start)
		}
	}
	return l
}

// Next returns the next layer, and the start of the first series that a later layer
// holds beside one of the same channel in this one, or telem.TimeStampMax when there is
// none. It returns false after the last layer. A frame with no samples has one layer.
func (l *Layers) Next() (layer framer.Frame, next telem.TimeStamp, ok bool) {
	if l.done {
		return framer.Frame{}, telem.TimeStampMax, false
	}
	if l.next == telem.TimeStampMax {
		l.done = true
		if len(l.queues) == 0 && l.loose.Count() == 0 {
			return l.whole, telem.TimeStampMax, true
		}
		return l.rest(l.loose), telem.TimeStampMax, true
	}
	layer, l.loose = l.loose, framer.Frame{}
	for i := range l.queues {
		if q := &l.queues[i]; len(q.pieces) > 0 {
			layer = q.before(l.next, layer)
		}
	}
	if layer.Count() == 0 {
		l.done = true
		return l.rest(layer), telem.TimeStampMax, true
	}
	next, l.next, l.done = l.next, telem.TimeStampMax, true
	for _, q := range l.queues {
		if len(q.pieces) == 0 {
			continue
		}
		l.done = false
		if len(q.pieces) > 1 {
			l.next = min(l.next, q.pieces[1].start)
		}
		if p := q.pieces[0]; int(p.times.Len())-p.from > l.most {
			l.next = min(l.next, p.times.ValueAt[telem.TimeStamp](p.from+l.most))
		}
	}
	return layer, next, true
}

// before moves the samples before at of the first series of q to layer.
func (q *queue) before(at telem.TimeStamp, layer framer.Frame) framer.Frame {
	first := &q.pieces[0]
	// The length of the series is not used, since it takes a scan of a text series.
	switch pos := firstAt(first.times, first.from, at); pos {
	case first.from:
		return layer
	case int(first.times.Len()):
		layer = layer.Append(q.key, first.series)
		q.pieces = q.pieces[1:]
	default:
		var head telem.Series
		head, first.series = Cut(first.series, pos-first.from, at)
		first.from = pos
		layer = layer.Append(q.key, head)
	}
	return layer
}

// rest appends every series that is left to layer.
func (l *Layers) rest(layer framer.Frame) framer.Frame {
	for _, q := range l.queues {
		for _, p := range q.pieces {
			layer = layer.Append(q.key, p.series)
		}
	}
	return layer
}
