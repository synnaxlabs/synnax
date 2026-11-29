// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"cmp"
	"encoding/binary"
	"maps"
	"slices"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// damage is an open segment of key whose bytes from stream offset from on may be
// damaged.
type damage struct {
	key  ChannelKey
	seg  state.Segment
	from int64
}

// checkTail checks the open segment seg of key, as segment.Committed.Damage does, and
// returns its damage, and false when it finds none.
func (e *engine) checkTail(key ChannelKey, seg state.Segment) (damage, bool, error) {
	h := e.budget.Open(e.fs, segmentName(key, seg.ID))
	s := e.committed(key, seg)
	from, damaged, err := s.Damage(h)
	if err = errors.Join(err, h.Close()); err != nil || !damaged {
		return damage{}, false, err
	}
	e.survived(errors.Wrapf(
		place.ErrCorrupt,
		"segment %d of key %d may be damaged, and its repair keeps the samples before "+
			"stream offset %d of its length %d",
		seg.ID,
		key,
		from,
		seg.Length,
	))
	return damage{key: key, seg: seg, from: from}, true, nil
}

// repairRecords returns the Tombstones that drop the samples each damaged open segment
// of the replayed state can reach, which the Restart after an unclean stop logs in its
// entry, so the drop is durable and visible before the first read. The Restart then
// seals the segments.
func (e *engine) repairRecords() ([]log.Record, error) {
	snapshot := e.state.Replayed()
	var damages []damage
	for _, ch := range snapshot.Channels {
		for _, seg := range ch.Segments {
			if seg.Sealed {
				continue
			}
			d, damaged, err := e.checkTail(ch.Key, seg)
			if err != nil {
				return nil, err
			}
			if damaged {
				damages = append(damages, d)
			}
		}
	}
	drops, err := e.drops(snapshot, damages)
	if err != nil {
		return nil, err
	}
	records := make([]log.Record, 0, len(drops))
	for _, d := range drops {
		left, right, held := edges(snapshot, d)
		if !held {
			continue
		}
		t, err := e.tombstone(d, left, right)
		if err != nil {
			return nil, err
		}
		records = append(records, t)
	}
	return records, nil
}

// dropDamaged logs, one at a time, the Tombstones that drop the samples each of
// damages can reach. A writer that takes over a damaged segment calls it.
func (e *engine) dropDamaged(damages []damage) error {
	snapshot, err := e.state.Snapshot()
	if err != nil {
		return err
	}
	drops, err := e.drops(snapshot, damages)
	if err != nil {
		return err
	}
	for _, d := range drops {
		if err = e.logDrop(d); err != nil {
			return err
		}
	}
	return nil
}

// logDrop logs a durable Tombstone of d under a delete claim of the state.
func (e *engine) logDrop(d drop) error {
	del, err := e.state.BeginDelete(d.key, d.start, d.end)
	if err != nil {
		return err
	}
	if del.Empty {
		return del.Release()
	}
	t, err := e.tombstone(d, del.Left, del.Right)
	if err == nil {
		err = del.Check(t)
	}
	if err == nil {
		var entry log.Entry
		entry.Add(t)
		_, err = e.log.Append(&entry).Wait()
	}
	return errors.Join(err, del.Release())
}

// drop is the time range of key, from start to end, that a repair drops. Its first
// sample has alignment at, and the sample before it has the stamp before.
type drop struct {
	key, clock ChannelKey
	start, end telem.TimeStamp
	at         telem.Alignment
	before     telem.TimeStamp
}

// point is the first sample of the pointer ptr, at position k in it, that a repair
// drops.
type point struct {
	ptr state.Pointer
	k   uint32
}

// drops returns the drops of damages. Each damaged pointer gives one time range, from
// the stamp of its first sample with a byte in the damage to its last stamp, and
// ranges that overlap merge. Every key that the clock of the pointer times drops each
// range of the clock, then the clock does, so each commit stays whole across its keys
// and data keys go before their clocks, as the state requires. A key's drop runs on to
// the end of its pointer that holds the end of a range.
func (e *engine) drops(snapshot *state.Snapshot, damages []damage) ([]drop, error) {
	groups := make(map[ChannelKey][]point, len(damages))
	for _, d := range damages {
		if err := e.addPoints(groups, d); err != nil {
			return nil, err
		}
	}
	timed := make(map[ChannelKey][]ChannelKey)
	for _, ch := range snapshot.Channels {
		if len(ch.Segments) == 0 {
			continue
		}
		if clock := ch.Segments[0].Clock; clock != ch.Key {
			timed[clock] = append(timed[clock], ch.Key)
		}
	}
	clocks := slices.Sorted(maps.Keys(groups))
	var out []drop
	for _, clock := range clocks {
		ranges, err := e.clockRanges(snapshot, clock, groups[clock])
		if err != nil {
			return nil, err
		}
		for _, key := range append(timed[clock], clock) {
			for _, r := range ranges {
				r.key = key
				r.end = runOn(snapshot, r)
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// addPoints adds the point of each pointer of d that has a byte at or after its damage
// to groups, under the clock of d.
func (e *engine) addPoints(groups map[ChannelKey][]point, d damage) error {
	clock := d.seg.Clock
	s := e.committed(d.key, d.seg)
	h := e.budget.Open(e.fs, segmentName(d.key, d.seg.ID))
	for _, p := range d.seg.Pointers {
		if int64(p.Offset)+int64(p.Length) <= d.from {
			continue
		}
		k, _, err := s.Cut(h, int64(p.Offset), p.Samples, p.Samples, d.from)
		if err != nil {
			return errors.Join(err, h.Close())
		}
		groups[clock] = append(groups[clock], point{ptr: p, k: k})
	}
	return h.Close()
}

// clockRanges returns the time range of each of points of clock, in time order, with
// ranges that overlap merged and no key set. A sample past the lowest cut of a stretch
// has no trusted stamp, so each stretch drops from that cut, with the stamp before it.
func (e *engine) clockRanges(
	snapshot *state.Snapshot,
	clock ChannelKey,
	points []point,
) ([]drop, error) {
	lowest := make(map[uint32]telem.Alignment, 1)
	for _, p := range points {
		at := p.ptr.Alignment.AddSamples(p.k)
		if low, ok := lowest[at.DomainIndex()]; !ok || at < low {
			lowest[at.DomainIndex()] = at
		}
	}
	before := make(map[uint32]telem.TimeStamp, len(lowest))
	ranges := make([]drop, 0, len(points))
	for _, p := range points {
		d := drop{clock: clock, start: p.ptr.First, end: p.ptr.Last + 1}
		d.at = lowest[p.ptr.Alignment.DomainIndex()]
		if d.at > p.ptr.Alignment {
			stamp, ok := before[d.at.DomainIndex()]
			if !ok {
				var err error
				if stamp, err = e.stampAt(snapshot, clock, d.at-1); err != nil {
					return nil, err
				}
				before[d.at.DomainIndex()] = stamp
			}
			d.start, d.before = stamp+1, stamp
		} else {
			d.at = p.ptr.Alignment
		}
		if d.start < d.end {
			ranges = append(ranges, d)
		}
	}
	slices.SortFunc(ranges, func(a, b drop) int {
		return cmp.Compare(a.start, b.start)
	})
	out := ranges[:0]
	for _, r := range ranges {
		if n := len(out); n > 0 && r.start < out[n-1].end {
			out[n-1].end = max(out[n-1].end, r.end)
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// runOn returns the end of d for its key: the end of d, or the end of the pointer of
// the key that holds the end of d inside it.
func runOn(snapshot *state.Snapshot, d drop) telem.TimeStamp {
	end := d.end
	for _, ch := range snapshot.Channels {
		if ch.Key != d.key {
			continue
		}
		for _, seg := range ch.Segments {
			for _, p := range seg.Pointers {
				if p.First < end && p.Last >= end {
					end = p.Last + 1
				}
			}
		}
	}
	return end
}

// stampAt reads the stamp of the sample of clock at alignment a from the segment that
// holds it in snapshot.
func (e *engine) stampAt(
	snapshot *state.Snapshot,
	clock ChannelKey,
	a telem.Alignment,
) (telem.TimeStamp, error) {
	for _, ch := range snapshot.Channels {
		if ch.Key != clock {
			continue
		}
		for _, seg := range ch.Segments {
			for _, q := range seg.Pointers {
				if q.Alignment.DomainIndex() != a.DomainIndex() || a < q.Alignment ||
					a >= q.Alignment.AddSamples(q.Samples) {
					continue
				}
				off := int64(q.Offset) +
					int64(a.SampleIndex()-q.Alignment.SampleIndex())*8
				b := make([]byte, 8)
				h := e.budget.Open(e.fs, segmentName(clock, seg.ID))
				rd := e.reader()
				err := rd.Read(h, e.committed(clock, seg), b, off)
				e.readers.Put(rd)
				if err = errors.Join(err, h.Close()); err != nil {
					return 0, err
				}
				return telem.TimeStamp(binary.LittleEndian.Uint64(b)), nil
			}
		}
	}
	return 0, errors.Newf("clock %d holds no stamp at alignment %d", clock, uint64(a))
}

// edges returns the pointer of the key of d in snapshot that holds its start inside
// it, the pointer that holds its end inside it, and whether the key holds any sample
// in the drop.
func edges(snapshot *state.Snapshot, d drop) (left, right *state.Edge, held bool) {
	last := d.end - 1
	for _, ch := range snapshot.Channels {
		if ch.Key != d.key {
			continue
		}
		for _, seg := range ch.Segments {
			for _, p := range seg.Pointers {
				if p.First > last || p.Last < d.start {
					continue
				}
				held = true
				if p.First < d.start {
					left = &state.Edge{Segment: seg, Pointer: p}
				}
				if p.Last >= d.end {
					right = &state.Edge{Segment: seg, Pointer: p}
				}
			}
		}
	}
	return left, right, held
}

// tombstone returns the Tombstone of d, which cuts left, the pointer that holds its
// start, at the alignment of d, with no stamp search. A drop ends after the last sample
// of a pointer, so right is nil.
func (e *engine) tombstone(d drop, left, right *state.Edge) (*log.Tombstone, error) {
	if right != nil {
		return nil, errors.Newf(
			"drop of key %d from %d to %d ends inside a pointer",
			d.key,
			d.start,
			d.end,
		)
	}
	t := &log.Tombstone{Key: d.key, Start: int64(d.start), End: int64(d.end)}
	if left != nil {
		var err error
		if t.Left, err = e.cutAtAlignment(d.key, left, d.at, d.before); err != nil {
			return nil, err
		}
	}
	e.survived(errors.Wrapf(
		place.ErrCorrupt,
		"dropped the samples of key %d from %d to %d after a damaged segment",
		d.key,
		d.start,
		d.end,
	))
	return t, nil
}

// cutAtAlignment returns the left cut of the pointer of edge, a pointer of key, at the
// sample with alignment a, whose previous sample has the stamp before.
func (e *engine) cutAtAlignment(
	key ChannelKey,
	edge *state.Edge,
	a telem.Alignment,
	before telem.TimeStamp,
) (*log.Cut, error) {
	p := edge.Pointer
	if p.Alignment.DomainIndex() != a.DomainIndex() || a <= p.Alignment ||
		a >= p.Alignment.AddSamples(p.Samples) {
		return nil, errors.Newf(
			"pointer of segment %d of key %d does not hold alignment %d inside it",
			edge.Segment.ID,
			key,
			uint64(a),
		)
	}
	k := a.SampleIndex() - p.Alignment.SampleIndex()
	h := e.budget.Open(e.fs, segmentName(key, edge.Segment.ID))
	s := e.committed(key, edge.Segment)
	_, offset, err := s.Cut(
		h,
		int64(p.Offset),
		p.Samples,
		k,
		int64(p.Offset)+int64(p.Length),
	)
	if err = errors.Join(err, h.Close()); err != nil {
		return nil, err
	}
	return &log.Cut{
		Segment:   edge.Segment.ID,
		Offset:    uint32(offset),
		Alignment: uint64(a),
		Stamp:     int64(before),
	}, nil
}

// survived reports err, which the DB survives and no call returns.
func (e *engine) survived(err error) {
	e.ins.L.Error("survived a storage fault", zap.Error(err))
}
