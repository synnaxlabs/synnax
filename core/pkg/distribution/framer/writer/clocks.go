// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"slices"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
)

// clocks splits each frame of a session with more than one handle into a frame for each
// handle, so a Cesium writer reads only the series of its clock, and joins the frames
// that the handles return into the frame that the session relays. The joined frame is
// the frame that the handles return when each gets the whole frame in turn.
type clocks struct {
	// route maps each key of a handle, and the clock of each handle, to the position
	// of the handle in the session.
	route map[cesium.ChannelKey]int
	parts []clockPart
	// dropped holds, at each raw position of the split frame, whether a handle left
	// out its series.
	dropped []bool
}

// clockPart is the frame of one handle in the running write.
type clockPart struct {
	keys   []cesium.ChannelKey
	series []telem.Series
	// at holds the raw position in the split frame of each series of the part.
	at []int
	// extra holds the series that the handle returned after those of the part.
	extra cesium.Frame
}

// newClocks returns the clocks of ws, or nil when ws holds one handle or none.
func newClocks(ws []*clockWriter) *clocks {
	if len(ws) < 2 {
		return nil
	}
	c := &clocks{
		route: make(map[cesium.ChannelKey]int, len(ws)),
		parts: make([]clockPart, len(ws)),
	}
	for i, w := range ws {
		c.route[w.clock] = i
		for _, key := range w.member.keys() {
			c.route[key] = i
		}
	}
	return c
}

// split splits fr into the frame of each handle. A series of a key that no handle
// writes stays in fr only.
func (c *clocks) split(fr cesium.Frame) {
	for i := range c.parts {
		p := &c.parts[i]
		p.keys, p.series, p.at = p.keys[:0], p.series[:0], p.at[:0]
		p.extra = cesium.Frame{}
	}
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		h, ok := c.route[key]
		if !ok {
			continue
		}
		p := &c.parts[h]
		p.keys = append(p.keys, key)
		p.series = append(p.series, fr.RawSeriesAt(i))
		p.at = append(p.at, i)
	}
	n := len(fr.RawKeys())
	c.dropped = slices.Grow(c.dropped[:0], n)[:n]
	clear(c.dropped)
}

// frame returns the frame of the handle at h.
func (c *clocks) frame(h int) cesium.Frame {
	p := &c.parts[h]
	return telem.MultiFrame(p.keys, p.series)
}

// merge puts the series of out, the frame that the handle at h returned, into fr at
// their raw positions, and records the series of the handle that out leaves out. A
// handle returns its series in the order of its frame, and may append more after them.
func (c *clocks) merge(fr cesium.Frame, h int, out cesium.Frame) {
	var (
		p    = &c.parts[h]
		keys = out.RawKeys()
		next = 0
	)
	for _, at := range p.at {
		for next < len(keys) && out.ShouldExcludeRaw(next) {
			next++
		}
		if next < len(keys) && keys[next] == fr.RawKeys()[at] {
			fr.SetRawSeriesAt(at, out.RawSeriesAt(next))
			next++
			continue
		}
		c.dropped[at] = true
	}
	for ; next < len(keys); next++ {
		if !out.ShouldExcludeRaw(next) {
			p.extra = p.extra.Append(keys[next], out.RawSeriesAt(next))
		}
	}
}

// join returns fr without the series that a handle left out, followed by the series
// that each handle appended, in the order of the handles.
func (c *clocks) join(fr cesium.Frame) cesium.Frame {
	changed := false
	for _, d := range c.dropped {
		changed = changed || d
	}
	for i := range c.parts {
		changed = changed || !c.parts[i].extra.Empty()
	}
	if !changed {
		return fr
	}
	joined := telem.AllocFrame[cesium.ChannelKey](len(fr.RawKeys()))
	for i, key := range fr.RawKeys() {
		if !fr.ShouldExcludeRaw(i) && !c.dropped[i] {
			joined = joined.Append(key, fr.RawSeriesAt(i))
		}
	}
	for i := range c.parts {
		for key, series := range c.parts[i].extra.Entries() {
			joined = joined.Append(key, series)
		}
	}
	return joined
}
