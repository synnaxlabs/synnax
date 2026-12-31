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
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
	"github.com/synnaxlabs/x/validate"
)

// timeStamper adds the time of each group that a frame lacks, and checks the time of
// each frame. ArrivalTimed stamps a group on arrival: a series spaces its stamps 1ns
// apart and starts after the last stamp of its group, so the stamps of a group rise
// across frames. It is not safe for concurrent use.
type timeStamper struct {
	groups []*stampGroup
	// groupOf maps the clock of each group and each of its channels to the group.
	groupOf map[cesium.ChannelKey]stampKey
	kind    stampKind
	// timeOf is the time_of source of the writer, or zero.
	timeOf channel.Key
	// frame counts the frames that stamp scans, so each channel of a group counts once
	// per frame.
	frame uint64
}

// stampKind is how a writer times its frames.
type stampKind uint8

const (
	// stampSupplied fails a frame that holds a group without its time.
	stampSupplied stampKind = iota
	// stampArrival stamps each group of a frame, and fails a frame that holds time.
	stampArrival
)

type stampKey struct {
	g *stampGroup
	// position is the position of a channel in g, or -1 for the clock of g.
	position int
}

// stampGroup is the channels of a writer that take one time.
type stampGroup struct {
	keys  channel.Keys
	clock cesium.ChannelKey
	// whole is true when a frame holds all channels of the group or none of them.
	whole bool
	// seenIn holds, for each of keys, the last frame that held it with samples.
	seenIn []uint64
	// last is the last stamp of the group.
	last telem.TimeStamp
	// clockAt, dataLen, and present hold the scan of the current frame: the raw
	// position of the time of the group, or -1, the length of its first data series
	// that is not empty, and how many of keys it holds with samples.
	clockAt int
	dataLen int64
	present int
}

// newTimeStamper returns a stamper for the channels in cfg.Keys, or nil when storage
// picked no clock. picked holds the clock that storage picked for each stored channel
// of cfg.Keys. The first stamp of each group is after cfg.Start.
func newTimeStamper(cfg Config, picked PickedClocks) *timeStamper {
	if len(picked) == 0 {
		return nil
	}
	st := &timeStamper{
		groupOf: make(map[cesium.ChannelKey]stampKey, len(picked)+1),
		kind:    stampSupplied,
		timeOf:  cfg.TimeOf,
	}
	if cfg.arrivalTimed() {
		st.kind = stampArrival
	}
	groups := cfg.TimeGroups
	if len(groups) == 0 {
		groups = []channel.Keys{lo.Filter(
			cfg.Keys,
			func(k channel.Key, _ int) bool { return picked[k] != 0 },
		)}
	}
	for _, keys := range groups {
		g := &stampGroup{
			keys:   keys,
			clock:  cesium.ChannelKey(picked[keys[0]]),
			whole:  len(cfg.TimeGroups) > 0,
			seenIn: make([]uint64, len(keys)),
			last:   cfg.Start,
		}
		for i, k := range keys {
			st.groupOf[cesium.ChannelKey(k)] = stampKey{g: g, position: i}
		}
		st.groupOf[g.clock] = stampKey{g: g, position: -1}
		st.groups = append(st.groups, g)
	}
	return st
}

// stamp returns fr with the time of each group that it lacks, or the error of a frame
// whose time does not fit the groups.
func (st *timeStamper) stamp(fr cesium.Frame) (cesium.Frame, error) {
	st.frame++
	for _, g := range st.groups {
		g.clockAt, g.dataLen, g.present = -1, 0, 0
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
		if ref.position < 0 {
			g.clockAt = i
			continue
		}
		n := fr.RawSeriesAt(i).Len()
		if n == 0 {
			continue
		}
		if g.seenIn[ref.position] != st.frame {
			g.seenIn[ref.position] = st.frame
			g.present++
		}
		if g.dataLen == 0 {
			g.dataLen = n
		}
	}
	var toAdd int
	for _, g := range st.groups {
		lacks, err := st.check(fr, g)
		if err != nil {
			return cesium.Frame{}, err
		}
		if lacks {
			toAdd++
		}
	}
	if toAdd == 0 {
		return fr, nil
	}
	fr = fr.Grow(toAdd)
	now := telem.Now()
	for _, g := range st.groups {
		if g.clockAt < 0 && g.dataLen > 0 {
			fr = fr.Append(g.clock, g.next(now))
		}
	}
	return fr, nil
}

// check reports whether the stamper adds the time of g to the scanned frame fr, or
// returns the error of a frame whose time does not fit g.
func (st *timeStamper) check(fr cesium.Frame, g *stampGroup) (bool, error) {
	if g.whole && g.present > 0 && g.present < len(g.keys) {
		return false, g.partialError(fr)
	}
	lacks := g.clockAt < 0 && g.present > 0
	switch st.kind {
	case stampSupplied:
		if lacks {
			return false, st.noTimeError(g.firstPresent(fr))
		}
		return false, nil
	case stampArrival:
		if g.clockAt >= 0 {
			return false, channelInvalid(
				g.keys[0],
				`takes its time on arrival, so a write cannot hold "time"`,
			)
		}
		return lacks, nil
	default:
		panic(errors.Newf("writer: unknown stamp kind %d", st.kind))
	}
}

// noTimeError returns the error of a frame that holds samples of key without their
// time.
func (st *timeStamper) noTimeError(key channel.Key) error {
	if st.timeOf == 0 {
		return channelInvalid(
			key,
			`has no time in the write. Add "time", or open the writer with `+
				`arrival_timed.`,
		)
	}
	return channel.Error{Key: key, Err: errors.Wrap(
		channel.Error{Key: st.timeOf, Err: validate.ErrValidation},
		`has no time in the write. Add the "time" of each sample, as you read it from `+
			`the time_of channel`,
	)}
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
	series.Clock = g.clock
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

// firstPresent returns the first channel of g that fr holds with samples.
func (g *stampGroup) firstPresent(fr cesium.Frame) channel.Key {
	key, _ := lo.Find(g.keys, presentIn(fr).Contains)
	return key
}

// partialError returns the error for fr, which holds some but not all channels of g.
func (g *stampGroup) partialError(fr cesium.Frame) error {
	present := presentIn(fr)
	in, _ := lo.Find(g.keys, present.Contains)
	out, _ := lo.Find(g.keys, func(k channel.Key) bool { return !present.Contains(k) })
	return channel.Error{Key: in, Err: errors.Wrap(
		channelInvalid(
			out,
			"is not in the write. A write holds all or none of the channels of a time "+
				"group.",
		),
		"is in the write",
	)}
}
