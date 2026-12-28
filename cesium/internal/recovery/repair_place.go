// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package recovery

import (
	"cmp"
	"maps"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// unnamedReason is the reason of each segment file that no record names.
const unnamedReason = "no record names it"

// later is what a repair reads from the valid frames after a bad frame.
type later struct {
	// created maps each segment that a Create makes to that Create.
	created map[uint64]log.Create
	// named maps each other segment that a record names to the first Commit that names
	// it, or to nil when none does.
	named map[uint64]*log.Commit
	// sealed maps each segment that a Seal seals to the first Seal of it.
	sealed map[uint64]*log.Seal
	// replaced maps the old segment of each Replace to that Replace.
	replaced map[uint64]*log.Replace
	// dropped holds the keys that a Drop drops.
	dropped set.Set[channel.Key]
	// deleted holds each Tombstone, by key, and deletes is their number. deletesBefore
	// maps each segment that a Commit names to the number of Tombstones before the
	// first such Commit.
	deleted       map[channel.Key][]deletion
	deletes       int
	deletesBefore map[uint64]int
	// limits are above every segment identity and alignment number that a record
	// names.
	limits state.Limits
}

// kills reports whether a Drop of key or one Tombstone of key that covers tr names
// every sample of key in tr.
func (l *later) kills(key channel.Key, tr telem.TimeRange) bool {
	return l.dropped.Contains(key) || slices.ContainsFunc(
		l.deleted[key],
		func(d deletion) bool { return d.timeRange.ContainsRange(tr) },
	)
}

// deletion is a Tombstone that a later holds.
type deletion struct {
	timeRange telem.TimeRange
	// order is the number of Tombstones before it.
	order int
}

func newLater() *later {
	return &later{
		created:       make(map[uint64]log.Create),
		named:         make(map[uint64]*log.Commit),
		sealed:        make(map[uint64]*log.Seal),
		replaced:      make(map[uint64]*log.Replace),
		dropped:       set.New[channel.Key](),
		deleted:       make(map[channel.Key][]deletion),
		deletesBefore: make(map[uint64]int),
	}
}

// add reads the records of an entry after a bad frame.
func (l *later) add(records []log.Record) {
	for _, rec := range records {
		l.raise(rec)
		switch rec := rec.(type) {
		case *log.Create:
			l.created[rec.Segment] = *rec
		case *log.Commit:
			for _, s := range rec.Slots {
				if l.named[s.Segment] == nil {
					l.named[s.Segment] = rec
					l.deletesBefore[s.Segment] = l.deletes
				}
			}
		case *log.Seal:
			l.name(rec.Segment)
			if l.sealed[rec.Segment] == nil {
				l.sealed[rec.Segment] = rec
			}
		case *log.Tombstone:
			l.deleted[rec.Key] = append(l.deleted[rec.Key], deletion{
				timeRange: telem.TimeStamp(rec.Start).Range(telem.TimeStamp(rec.End)),
				order:     l.deletes,
			})
			l.deletes++
			for _, c := range []*log.Cut{rec.Left, rec.Right} {
				if c != nil {
					l.name(c.Segment)
				}
			}
		case *log.Replace:
			l.name(rec.Old)
			l.name(rec.New)
			l.replaced[rec.Old] = rec
		case *log.Check:
			l.name(rec.Segment)
		case *log.Drop:
			l.dropped.Add(rec.Key)
		}
	}
}

// raise raises the limits of l above the values that rec names.
func (l *later) raise(rec log.Record) {
	segment := func(id uint64) { l.limits.Segments = max(l.limits.Segments, id+1) }
	alignment := func(a uint64) {
		n := uint64(telem.Alignment(a).DomainIndex()) + 1
		l.limits.Alignments = max(l.limits.Alignments, n)
	}
	switch rec := rec.(type) {
	case *log.Reserve:
		l.limits.Segments = max(l.limits.Segments, rec.Segments)
		l.limits.Alignments = max(l.limits.Alignments, rec.Alignments)
	case *log.Create:
		segment(rec.Segment)
	case *log.Commit:
		alignment(rec.Alignment)
		for _, s := range rec.Slots {
			segment(s.Segment)
		}
	case *log.Seal:
		segment(rec.Segment)
	case *log.Tombstone:
		for _, c := range []*log.Cut{rec.Left, rec.Right} {
			if c != nil {
				segment(c.Segment)
				alignment(c.Alignment)
			}
		}
	case *log.Replace:
		segment(max(rec.Old, rec.New))
		for _, p := range rec.Pointers {
			alignment(p.Alignment)
		}
	case *log.Check:
		segment(rec.Segment)
	}
}

func (l *later) name(segment uint64) {
	if _, ok := l.named[segment]; !ok {
		l.named[segment] = nil
	}
}

// held is a segment that the state holds, with its key.
type held struct {
	key channel.Key
	seg state.Segment
}

// heldSegments returns the segments that the state of rp holds now, by identity.
func (rp *repairer) heldSegments() map[uint64]held {
	out := make(map[uint64]held)
	for _, ch := range rp.state.ReplaySnapshot().Channels {
		for seg := range ch.All() {
			out[seg.ID] = held{key: ch.Key, seg: *seg}
		}
	}
	return out
}

// orphan is a segment file whose segment the state lacks. aside is true when an earlier
// repair set the file aside.
type orphan struct {
	key   channel.Key
	id    uint64
	file  uint16
	size  int64
	aside bool
}

// name returns the name of the file of o.
func (o orphan) name() string {
	if o.aside {
		return names.Segment(o.key, o.id) + names.UnrecoveredSuffix
	}
	return names.Segment(o.key, o.id)
}

// placement is an orphan that the place search places.
type placement struct {
	orphan
	cfg segment.Config
}

// place searches the type and clock of each orphan that a record of the gap names, and
// returns those that it places. It lists as unrecovered each one that it cannot place,
// and each orphan that no record after the first bad frame names, unless its file is
// empty, the state left the segment, or a later Drop drops its key: the next open
// removes those files, except those that an earlier repair set aside.
func (rp *repairer) place(segs map[uint64]held) ([]placement, error) {
	named, err := rp.orphans(segs)
	if err != nil {
		return nil, err
	}
	keys := set.New[channel.Key]()
	for _, o := range named {
		keys.Add(o.key)
	}
	var placed []placement
	for _, o := range named {
		p, reason, err := rp.search(o, keys, segs)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			rp.unrecover(o, reason)
			continue
		}
		placed = append(placed, p)
	}
	return placed, nil
}

// unrecover lists o as unrecovered for reason, once.
func (rp *repairer) unrecover(o orphan, reason string) {
	if slices.ContainsFunc(rp.rep.Unrecovered, func(f RepairFile) bool {
		return f.Key == o.key && f.Segment == o.id
	}) {
		return
	}
	if o.aside {
		rp.aside.Add(o.id)
	}
	rp.rep.Unrecovered = append(rp.rep.Unrecovered, RepairFile{
		Key:     o.key,
		Segment: o.id,
		file:    o.file,
		Bytes:   telem.Size(o.size),
		Reason:  reason,
	})
}

// orphans adds to rp.files each segment file whose segment the state lacks, never left,
// and no later Create makes. It returns those that a record of the gap names, in order
// of key and identity, and lists as unrecovered those that hold a byte and that no
// later record names.
func (rp *repairer) orphans(segs map[uint64]held) ([]orphan, error) {
	keys, err := names.ListDirs(rp.fs)
	if err != nil {
		return nil, err
	}
	var named []orphan
	for _, key := range keys {
		infos, err := rp.fs.List(names.Dir(key))
		if err != nil {
			return nil, err
		}
		for _, info := range infos {
			stem, aside := strings.CutSuffix(info.Name(), names.UnrecoveredSuffix)
			id, ok := names.ParseNumber(stem, ".seg")
			if !ok {
				continue
			}
			_, isHeld := segs[id]
			_, created := rp.all.created[id]
			_, dead := rp.dead[id]
			if isHeld || created || dead {
				continue
			}
			rp.files[id] = key
			o := orphan{key: key, id: id, size: info.Size(), aside: aside}
			_, later := rp.all.named[id]
			if _, ok := rp.gap.named[id]; ok {
				named = append(named, o)
			} else if !later && o.size > 0 && !rp.all.dropped.Contains(key) {
				rp.unrecover(o, unnamedReason)
			}
		}
	}
	slices.SortFunc(named, func(a, b orphan) int {
		return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.id, b.id))
	})
	return named, nil
}

// search searches the type and clock of o by the checksums of its blocks, and of its
// last block at the length of the first later record, among every type code and these
// clocks: the key of each orphan of keys, the clocks of the segments of its key, the
// clock of each segment of the first later Commit that names o, and the index in the
// channel file of a converted key. When it places nothing, it searches again among
// the other clocks of segs, since a key that a writer wrote without its index and that
// lost every segment names its clock nowhere else. It returns why it places nothing,
// or an empty reason.
func (rp *repairer) search(
	o orphan,
	keys set.Set[channel.Key],
	segs map[uint64]held,
) (placement, string, error) {
	clocks := set.New[uint32]()
	for k := range keys {
		clocks.Add(k)
	}
	for _, h := range segs {
		if h.key == o.key {
			clocks.Add(h.seg.Clock)
		}
	}
	if c := rp.gap.named[o.id]; c != nil {
		for _, s := range c.Slots {
			if clock, ok := rp.clockOf(s.Segment, segs); ok {
				clocks.Add(clock)
			}
		}
	}
	ch, ok, err := readChannel(rp.fs, rp.cfg.MetaCodec, rp.r.DB, o.key)
	if err != nil {
		return placement{}, "", err
	}
	if ok && ch.Index != 0 {
		clocks.Add(ch.Index)
	}
	p, reason, err := rp.searchClocks(o, clocks)
	if err != nil || reason == "" {
		return p, reason, err
	}
	others := set.New[uint32]()
	for _, h := range segs {
		if !clocks.Contains(h.seg.Clock) {
			others.Add(h.seg.Clock)
		}
	}
	if len(others) == 0 {
		return p, reason, nil
	}
	wide, wideReason, err := rp.searchClocks(o, others)
	if err != nil || wideReason == "" {
		return wide, wideReason, err
	}
	return p, reason, nil
}

// searchClocks searches the type and clock of o among every type code and clocks, as
// search does.
func (rp *repairer) searchClocks(
	o orphan,
	clocks set.Set[uint32],
) (placement, string, error) {
	var candidates []segment.Config
	for code := range telem.DataTypeCode(math.MaxUint8) {
		dt := code.DataType()
		if dt == "" {
			continue
		}
		for _, clock := range slices.Sorted(maps.Keys(clocks)) {
			candidates = append(candidates, segment.Config{
				DB:       rp.r.DB,
				ID:       o.id,
				DataType: uint8(code),
				Clock:    clock,
				Version:  segment.VersionOf(uint8(code)),
				Variable: dt.IsVariable(),
			})
		}
	}
	f, err := rp.fs.Open(o.name(), os.O_RDONLY)
	if err != nil {
		return placement{}, "", err
	}
	var tail *segment.Tail
	if length, crc, ok := rp.after.end(o.id); ok {
		tail = &segment.Tail{Length: length, CRC: crc}
	}
	cfg, reason, err := segment.Search(f, o.size, candidates, tail)
	if err = errors.Join(err, f.Close()); err != nil {
		return placement{}, "", err
	}
	return placement{orphan: o, cfg: cfg}, reason, nil
}

// clockOf returns the clock of segment, which the state holds or a later Create makes,
// and false when neither.
func (rp *repairer) clockOf(segment uint64, segs map[uint64]held) (uint32, bool) {
	if c, ok := rp.all.created[segment]; ok {
		return c.Clock, true
	}
	h, ok := segs[segment]
	return h.seg.Clock, ok
}
