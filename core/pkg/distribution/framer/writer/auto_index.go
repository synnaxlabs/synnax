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
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// withIndexes returns cfg with the index of each data channel in cfg.Keys that cfg
// lacks. indexes maps each data channel to its index. An added index takes the highest
// authority of the data channels it indexes, since a write to a data channel needs a
// write to its index. cfg must hold one authority per key.
func withIndexes(cfg Config, indexes map[channel.Key]channel.Key) Config {
	var (
		n        = len(cfg.Keys)
		existing = set.New(cfg.Keys...)
		added    map[channel.Key]int
	)
	for i := range n {
		idx, ok := indexes[cfg.Keys[i]]
		if !ok || existing.Contains(idx) {
			continue
		}
		if j, ok := added[idx]; ok {
			cfg.Authorities[j] = max(cfg.Authorities[j], cfg.Authorities[i])
			continue
		}
		if added == nil {
			added = make(map[channel.Key]int)
		}
		added[idx] = len(cfg.Keys)
		cfg.Keys = append(cfg.Keys, idx)
		cfg.Authorities = append(cfg.Authorities, cfg.Authorities[i])
	}
	return cfg
}

// indexStamper adds the series of each index that a frame lacks while it holds a data
// channel of that index, and checks the time of each frame. AutoIndex and ArrivalTimed
// stamp an index on arrival: a series spaces its stamps 1ns apart and starts after the
// last stamp of its group, so the stamps of a group rise across frames. A group of time
// groups over several indexes takes one series, under each of its indexes. Time groups
// with supplied time copy the series of the clock of each group under its other
// indexes. TimeOf takes the stamps of the source, so a frame holds no index. It is not
// safe for concurrent use.
type indexStamper struct {
	groups []*stampGroup
	// groupOf maps each key of a group, its indexes included, to the group, and to the
	// position of the key in the indexes of the group, or -1 for a data channel.
	groupOf map[cesium.ChannelKey]stampKey
	kind    stampKind
	// frame counts the frames that stamp scans, so each channel of a group counts once
	// per frame.
	frame uint64
}

// stampKind is how a writer times its frames.
type stampKind uint8

const (
	// stampAuto stamps a group whose index a frame lacks, and keeps the stamps that a
	// frame holds.
	stampAuto stampKind = iota
	// stampArrival stamps each group of a frame, and fails a frame that holds time.
	stampArrival
	// stampSupplied copies the time of each group of a frame under its other indexes,
	// and fails a frame that holds a group without its time.
	stampSupplied
	// stampTimeOf fails a frame that holds time, and adds nothing.
	stampTimeOf
)

type stampKey struct {
	g        *stampGroup
	position int
	// ordinal is the position of a data channel in the time groups of g, or -1.
	ordinal int
}

// stampGroup is a set of time groups or, with no time groups, a written index, and the
// written data channels it times.
type stampGroup struct {
	// indexes holds the indexes of the group, its clock first.
	indexes []cesium.ChannelKey
	// declared holds the time groups of the set. It is nil for a group of one index.
	declared []channel.Keys
	// indexOf maps each data channel of declared to its index.
	indexOf map[channel.Key]channel.Key
	// size is the number of channels of declared.
	size int
	// seenIn holds, for each channel of declared, the last frame that held it with
	// samples.
	seenIn []uint64
	// last is the last stamp of the group.
	last telem.TimeStamp
	// clockAt, otherAt, dataLen, and present hold the scan of the current frame: the
	// raw position of the series of the clock and of another index of the group, or
	// -1, the length of its first data series that is not empty, and how many distinct
	// data channels it holds with samples.
	clockAt int
	otherAt int
	dataLen int64
	present int
}

// newIndexStamper returns a stamper for the channels in cfg.Keys, or nil when cfg
// neither stamps nor declares time and writes no channel with no index. indexes maps
// each data channel to its index, and picked each data channel with no index to the
// clock that storage picked for it, which the stamper treats as a written index. The
// first stamp of each group is after cfg.Start.
func newIndexStamper(
	cfg Config,
	indexes map[channel.Key]channel.Key,
	picked PickedClocks,
) *indexStamper {
	st := &indexStamper{groupOf: make(map[cesium.ChannelKey]stampKey)}
	switch {
	case *cfg.AutoIndex:
		st.kind = stampAuto
	case cfg.arrivalTimed():
		st.kind = stampArrival
	case cfg.TimeOf != 0:
		st.kind = stampTimeOf
	case len(cfg.TimeGroups) > 0 || len(picked) > 0:
		st.kind = stampSupplied
	default:
		return nil
	}
	clockOf := func(k channel.Key) (channel.Key, bool) {
		if clock, ok := picked[k]; ok {
			return clock, true
		}
		index, ok := indexes[k]
		return index, ok
	}
	if len(cfg.TimeGroups) > 0 {
		sets := newTimeSets(cfg.TimeGroups, func(k channel.Key) channel.Key {
			clock, _ := clockOf(k)
			return clock
		})
		for _, ts := range sets {
			g := &stampGroup{
				indexes:  ts.indexes.Uint32(),
				declared: ts.groups,
				indexOf:  indexes,
				last:     cfg.Start,
			}
			if len(picked) > 0 {
				g.indexOf = make(map[channel.Key]channel.Key, len(indexes)+len(picked))
				maps.Copy(g.indexOf, indexes)
				maps.Copy(g.indexOf, picked)
			}
			for i, index := range g.indexes {
				st.groupOf[index] = stampKey{g: g, position: i, ordinal: -1}
			}
			for _, group := range ts.groups {
				for _, k := range group {
					st.groupOf[uint32(k)] = stampKey{
						g:        g,
						position: -1,
						ordinal:  g.size,
					}
					g.size++
				}
			}
			g.seenIn = make([]uint64, g.size)
			st.groups = append(st.groups, g)
		}
		return st
	}
	keys := cfg.Keys.Uint32()
	if st.kind == stampTimeOf {
		// The data channels take no part in the check, so only their indexes are
		// mapped.
		for _, k := range keys {
			index, ok := indexes[channel.Key(k)]
			idx := cesium.ChannelKey(index)
			if _, mapped := st.groupOf[idx]; !ok || mapped {
				continue
			}
			g := &stampGroup{indexes: []cesium.ChannelKey{idx}}
			st.groups = append(st.groups, g)
			st.groupOf[idx] = stampKey{g: g, ordinal: -1}
		}
		return st
	}
	written := set.New(keys...)
	for _, k := range keys {
		_, unindexed := picked[channel.Key(k)]
		index, ok := clockOf(channel.Key(k))
		idx := cesium.ChannelKey(index)
		if !ok || (!unindexed && (st.kind == stampSupplied || !written.Contains(idx))) {
			continue
		}
		ref, ok := st.groupOf[idx]
		if !ok {
			ref = stampKey{g: &stampGroup{
				indexes: []cesium.ChannelKey{idx},
				last:    cfg.Start,
			}, ordinal: -1}
			st.groups = append(st.groups, ref.g)
			st.groupOf[idx] = ref
		}
		st.groupOf[k] = stampKey{g: ref.g, position: -1, ordinal: -1}
	}
	return st
}

// sets returns keys with every other index of each group whose index keys holds.
func (st *indexStamper) sets(keys channel.Keys) channel.Keys {
	extended := slices.Clip(keys)
	for _, k := range keys {
		ref, ok := st.groupOf[uint32(k)]
		if !ok || ref.position < 0 || len(ref.g.indexes) < 2 {
			continue
		}
		for _, index := range ref.g.indexes {
			if !extended.Contains(channel.Key(index)) {
				extended = append(extended, channel.Key(index))
			}
		}
	}
	return extended
}

// stamp returns fr with the series of each index it lacks, or the error of a frame
// whose time does not fit the groups.
func (st *indexStamper) stamp(fr cesium.Frame) (cesium.Frame, error) {
	st.frame++
	for _, g := range st.groups {
		g.clockAt, g.otherAt, g.dataLen, g.present = -1, -1, 0, 0
	}
	for i, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		ref, ok := st.groupOf[k]
		if !ok {
			continue
		}
		g := ref.g
		switch {
		case ref.position == 0:
			g.clockAt = i
		case ref.position > 0:
			g.otherAt = i
		default:
			if n := fr.RawSeriesAt(i).Len(); n > 0 {
				if ref.ordinal < 0 {
					g.present++
				} else if g.seenIn[ref.ordinal] != st.frame {
					g.seenIn[ref.ordinal] = st.frame
					g.present++
				}
				if g.dataLen == 0 {
					g.dataLen = n
				}
			}
		}
	}
	var toAdd int
	for _, g := range st.groups {
		n, err := st.check(fr, g)
		if err != nil {
			return cesium.Frame{}, err
		}
		toAdd += n
	}
	if toAdd == 0 {
		return fr, nil
	}
	fr = fr.Grow(toAdd)
	now := telem.Now()
	for _, g := range st.groups {
		fr = st.add(fr, g, now)
	}
	return fr, nil
}

// check returns how many series the scanned frame fr lacks for g, or the error of a
// frame whose time does not fit g.
func (st *indexStamper) check(fr cesium.Frame, g *stampGroup) (int, error) {
	if g.size > 0 && g.present > 0 && g.present < g.size {
		return 0, g.partialError(fr)
	}
	switch st.kind {
	case stampArrival:
		if at := max(g.clockAt, g.otherAt); at >= 0 {
			return 0, channelInvalid(
				channel.Key(fr.RawKeys()[at]),
				`is time, and the writer takes its time on arrival, so a write `+
					`cannot hold "time"`,
			)
		}
		if g.dataLen > 0 {
			return len(g.indexes), nil
		}
	case stampSupplied:
		if g.otherAt >= 0 {
			return 0, channelInvalid(
				channel.Key(fr.RawKeys()[g.otherAt]),
				"is not the time of this group. Write its time once",
			)
		}
		if g.present == 0 {
			return 0, nil
		}
		if g.clockAt < 0 && g.declared == nil {
			return 0, channelInvalid(
				st.firstData(fr, g),
				`has no index channel, so storage holds no time for it. A write of `+
					`its group needs "time"`,
			)
		}
		if g.clockAt < 0 {
			return 0, channelInvalid(
				g.firstPresent(fr),
				`has no time in the write. Add "time", or open the writer with `+
					`arrival_timed or time_of`,
			)
		}
		return len(g.indexes) - 1, nil
	case stampTimeOf:
		if at := max(g.clockAt, g.otherAt); at >= 0 {
			return 0, channelInvalid(
				channel.Key(fr.RawKeys()[at]),
				`is time, and the writer takes its time from its time_of channel, so `+
					`a write cannot hold "time"`,
			)
		}
	case stampAuto:
		if g.clockAt < 0 && g.dataLen > 0 {
			return 1, nil
		}
	default:
		panic(errors.Newf("writer: unknown stamp kind %d", st.kind))
	}
	return 0, nil
}

// add appends to fr the series that the scanned frame lacks for g.
func (st *indexStamper) add(
	fr cesium.Frame,
	g *stampGroup,
	now telem.TimeStamp,
) cesium.Frame {
	switch st.kind {
	case stampArrival:
		if g.dataLen == 0 {
			return fr
		}
		return g.appendUnder(fr, g.indexes, g.next(now))
	case stampSupplied:
		if g.present == 0 || len(g.indexes) < 2 {
			return fr
		}
		return g.appendUnder(fr, g.indexes[1:], fr.RawSeriesAt(g.clockAt))
	case stampAuto:
		if g.clockAt >= 0 || g.dataLen == 0 {
			return fr
		}
		return fr.Append(g.indexes[0], g.next(now))
	case stampTimeOf:
		return fr
	default:
		panic(errors.Newf("writer: unknown stamp kind %d", st.kind))
	}
}

// appendUnder appends series to fr under each of indexes. The series share the stamps.
func (g *stampGroup) appendUnder(
	fr cesium.Frame,
	indexes []cesium.ChannelKey,
	series telem.Series,
) cesium.Frame {
	for _, index := range indexes {
		series.Clock = index
		fr = fr.Append(index, series)
	}
	return fr
}

// next returns the next dataLen stamps of the group, from now or after its last stamp.
func (g *stampGroup) next(now telem.TimeStamp) telem.Series {
	t0 := max(now, g.last+1)
	// One allocation: the stamps are written into the series buffer directly.
	series := telem.MakeSeries(telem.TimestampT, int(g.dataLen))
	stamps := unsafe.CastSlice[byte, telem.TimeStamp](series.Data)
	for j := range stamps {
		stamps[j] = t0 + telem.TimeStamp(j)
	}
	g.last = stamps[len(stamps)-1]
	series.Clock = g.indexes[0]
	return series
}

// presentIn returns the channels that fr holds with samples.
func presentIn(fr cesium.Frame) set.Set[channel.Key] {
	present := set.New[channel.Key]()
	for i, k := range fr.RawKeys() {
		if !fr.ShouldExcludeRaw(i) && fr.RawSeriesAt(i).Len() > 0 {
			present.Add(channel.Key(k))
		}
	}
	return present
}

// firstData returns the first data channel of g that fr holds with samples.
func (st *indexStamper) firstData(fr cesium.Frame, g *stampGroup) channel.Key {
	for i, k := range fr.RawKeys() {
		ref, ok := st.groupOf[k]
		if ok && ref.g == g && ref.position < 0 && !fr.ShouldExcludeRaw(i) &&
			fr.RawSeriesAt(i).Len() > 0 {
			return channel.Key(k)
		}
	}
	return 0
}

// firstPresent returns the first channel of the time groups of g that fr holds.
func (g *stampGroup) firstPresent(fr cesium.Frame) channel.Key {
	present := presentIn(fr)
	for _, group := range g.declared {
		for _, k := range group {
			if present.Contains(k) {
				return k
			}
		}
	}
	return 0
}

// partialError returns the error for fr, which holds some but not all channels of the
// time groups of g. It names a channel of a time group that fr holds in part, or else
// two channels of groups of g that share an index, one in fr and one not.
func (g *stampGroup) partialError(fr cesium.Frame) error {
	present := presentIn(fr)
	for _, group := range g.declared {
		var in, out channel.Key
		for _, k := range group {
			if present.Contains(k) {
				in = lo.Ternary(in == 0, k, in)
			} else {
				out = lo.Ternary(out == 0, k, out)
			}
		}
		if in != 0 && out != 0 {
			return channel.Error{Key: in, Err: errors.Wrap(
				channelInvalid(
					out,
					"is not in the write. A write holds all or none of the channels "+
						"of a time group",
				),
				"is in the write",
			)}
		}
	}
	// Each group is whole or absent, and the groups of g connect over shared indexes,
	// so a group in fr and a group out of it share an index.
	for _, in := range g.declared {
		if !present.Contains(in[0]) {
			continue
		}
		for _, out := range g.declared {
			if present.Contains(out[0]) {
				continue
			}
			for _, a := range in {
				for _, b := range out {
					index := g.indexOf[a]
					if index != g.indexOf[b] {
						continue
					}
					return channel.Error{Key: a, Err: errors.Wrap(
						channel.Error{Key: b, Err: errors.Wrap(
							channelInvalid(
								index,
								"is the index channel of both, so a write holds both "+
									"or neither",
							),
							"is not in the write, and has the same index channel",
						)},
						"is in the write",
					)}
				}
			}
		}
	}
	return invalid("a write holds part of a set of time groups")
}
