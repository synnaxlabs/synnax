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
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/files"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// checkFiles compares the state after the last gap with the segment files. It takes
// each segment whose file is gone out of the state with the data that it times, sets
// aside each file that holds only samples outside the state, and lists each segment
// whose file is shorter than its committed length, which stays in the state.
func (rp *repairer) checkFiles() error {
	segs := rp.heldSegments()
	if _, err := rp.dropMissing(segs); err != nil {
		return err
	}
	if err := rp.dropUntimed(rp.heldSegments()); err != nil {
		return err
	}
	if err := rp.keepEmptied(); err != nil {
		return err
	}
	if err := rp.dropUnfilled(); err != nil {
		return err
	}
	for _, h := range rp.heldSegments() {
		info, err := rp.statSegment(h.key, h.seg.ID, h.seg.File)
		if err != nil {
			return err
		}
		rp.listShort(h, info.Size())
	}
	return rp.listUnnamed()
}

// listUnnamed lists each old data file left without a segment. Several segments can
// name one file, including records that the repair put back from parts.
func (rp *repairer) listUnnamed() error {
	keys, err := names.ListDirs(rp.fs)
	if err != nil {
		return err
	}
	for _, key := range keys {
		infos, err := rp.fs.List(names.Dir(key))
		if err != nil {
			return err
		}
		files := set.New[uint16]()
		for _, info := range infos {
			if n, ok := names.ParseOldData(info.Name()); ok && !info.IsDir() {
				files.Add(n)
			}
		}
		if len(files) == 0 {
			continue
		}
		for _, seg := range rp.state.ReplaySegments(key) {
			files.Remove(seg.File)
		}
		for _, file := range slices.Sorted(maps.Keys(files)) {
			rp.rep.Unnamed = append(rp.rep.Unnamed, names.Data(key, 0, file))
		}
	}
	return nil
}

// emptiedReason is the reason of each segment file that holds only extents that the
// repair lists.
const emptiedReason = "the repair places none of its samples"

// keepEmptied sets aside the file of each segment that has an unplaced or untimed
// extent or an unchecked tail and no pointer, unless a Drop drops its key.
func (rp *repairer) keepEmptied() error {
	segs := rp.heldSegments()
	for _, r := range slices.Concat(rp.rep.Unplaced, rp.rep.Untimed, rp.rep.Tails) {
		h, isHeld := segs[r.Segment]
		_, dead := rp.dead[r.Segment]
		emptied := isHeld && h.seg.Pointers.Len() == 0
		buried := !isHeld && dead && !rp.all.dropped.Contains(r.Key)
		if !emptied && !buried {
			continue
		}
		// An old file can hold other segments and must stay in place for an undo.
		var err error
		if r.file == 0 {
			err = rp.setAside(r.Key, state.Segment{ID: r.Segment}, emptiedReason)
		} else if emptied {
			err = rp.state.Remove(r.Key, r.Segment)
		}
		if err != nil {
			return err
		}
		delete(segs, r.Segment)
	}
	return nil
}

// unfilledReason is the reason of each copy whose Replace the repair skipped.
const unfilledReason = "the record of its samples breaks a rule after the repair"

// dropUnfilled sets aside the file of each encoded segment with no pointer: a copy
// whose Create applied and whose Replace did not. No writer goes on in an encoded
// segment, and a head that names one that is not sealed does not load.
func (rp *repairer) dropUnfilled() error {
	for _, h := range rp.heldSegments() {
		if h.seg.Pointers.Len() > 0 ||
			!files.CommittedOf(rp.r.DB, h.key, h.seg).Encoded() {
			continue
		}
		if err := rp.setAside(h.key, h.seg, unfilledReason); err != nil {
			return err
		}
	}
	return nil
}

// setAside takes seg of key out of the state, if the state holds it, and lists its file
// as unrecovered for reason, so that the repair renames the file: the next open would
// seal the segment and remove it. A version 0 segment keeps its old data file in place,
// as other segments share it. A segment with no file stays as it is.
func (rp *repairer) setAside(key channel.Key, seg state.Segment, reason string) error {
	info, err := rp.statSegment(key, seg.ID, seg.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	o := orphan{key: key, id: seg.ID, file: seg.File, size: info.Size()}
	if seg.File != 0 {
		o.size = int64(seg.Length)
	} else {
		o.aside = names.IsUnrecovered(info.Name())
	}
	rp.unrecover(o, reason)
	if _, _, ok := rp.state.ReplaySegment(seg.ID); !ok {
		return nil
	}
	return rp.state.Remove(key, seg.ID)
}

// openSegment opens the file of segment of key to read, under its own name or the name
// that an earlier repair which stopped before its commit point gave it.
func (rp *repairer) openSegment(
	key channel.Key,
	segment uint64,
	file uint16,
) (xfs.File, error) {
	name := names.Data(key, segment, file)
	f, err := rp.fs.Open(name, os.O_RDONLY)
	if file != 0 || !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	return rp.fs.Open(name+names.UnrecoveredSuffix, os.O_RDONLY)
}

// readCommitted checks old data whenever the state has its Check record, even when
// ordinary reads run without checks. A check file alone proves nothing.
func (rp *repairer) readCommitted(
	key channel.Key,
	seg state.Segment,
) (segment.Committed, error) {
	com := files.CommittedOf(rp.r.DB, key, seg)
	if !seg.Checked {
		return com, nil
	}
	if rp.checked.ID == seg.ID && rp.checked.Key == key {
		return rp.checked, nil
	}
	var err error
	com.Checks, err = files.ReadChecks(rp.fs, com)
	if err != nil {
		return com, errors.Wrapf(err, "key %d", key)
	}
	rp.checked = com
	return com, nil
}

// source is the file that holds the samples of a segment: its own, or that of its
// nearest copy when its own is gone.
type source struct {
	// seg is the segment whose file it is.
	seg state.Segment
	// copied is the Replace that made the copy, or nil for the file of the segment.
	copied *log.Replace
}

// offset returns the stream offset in the file of s of the sample at alignment a of a
// segment whose pointer p holds it, with density bytes for each sample, and false when
// the file does not hold it.
func (s source) offset(
	p state.Pointer,
	a telem.Alignment,
	density int64,
) (int64, bool) {
	if s.copied == nil {
		return int64(p.Offset) + int64(a-p.Alignment)*density, true
	}
	for _, q := range s.copied.Pointers {
		start := telem.Alignment(q.Alignment)
		if start.DomainIndex() == a.DomainIndex() && start <= a &&
			a < start.AddSamples(q.Samples) {
			return int64(q.Offset) + int64(a-start)*density, true
		}
	}
	return 0, false
}

// sourceOf returns the file that holds the samples of seg, a segment of key: its own,
// or, when that is gone, the file of its nearest copy. With neither, it returns the
// file of seg, which does not open.
func (rp *repairer) sourceOf(key channel.Key, seg state.Segment) (source, error) {
	_, err := rp.statSegment(key, seg.ID, seg.File)
	if !errors.Is(err, os.ErrNotExist) {
		return source{seg: seg}, err
	}
	r, ok, err := rp.copyOf(key, seg.ID)
	if err != nil || !ok {
		return source{seg: seg}, err
	}
	cr := rp.after.created[r.New]
	return source{seg: segmentOfCopy(&cr, r), copied: r}, nil
}

// copyOf returns the Replace that made the nearest copy of the segment id of key: the
// first copy, along the later Replaces from id, whose file exists and passes the checks
// of its Replace. A later copy can only hold fewer of the samples of id. It returns
// false when no copy does.
func (rp *repairer) copyOf(key channel.Key, id uint64) (*log.Replace, bool, error) {
	for r := rp.after.replaced[id]; r != nil; r = rp.after.replaced[r.New] {
		cr, ok := rp.after.created[r.New]
		if !ok || cr.Key != key {
			return nil, false, nil
		}
		fails, checked := rp.copies[r.New]
		if !checked {
			var err error
			if fails, err = rp.checkCopy(&cr, r); err != nil {
				return nil, false, err
			}
			rp.copies[r.New] = fails
		}
		if fails == nil {
			return r, true, nil
		}
	}
	return nil, false, nil
}

// segmentOfCopy returns the segment of the copy that cr makes, at the length and the
// tail checksum that r gives it.
func segmentOfCopy(cr *log.Create, r *log.Replace) state.Segment {
	return state.Segment{
		ID:       r.New,
		Clock:    cr.Clock,
		Version:  cr.Version,
		DataType: cr.DataType,
		Unit:     cr.Unit,
		Length:   r.Length,
		TailCRC:  r.TailCRC,
	}
}

// statSegment returns the information of the file that openSegment opens.
func (rp *repairer) statSegment(
	key channel.Key,
	segment uint64,
	file uint16,
) (os.FileInfo, error) {
	name := names.Data(key, segment, file)
	info, err := rp.fs.Stat(name)
	if file != 0 || !errors.Is(err, os.ErrNotExist) {
		return info, err
	}
	return rp.fs.Stat(name + names.UnrecoveredSuffix)
}

// dropMissing takes each segment of segs whose file is gone out of segs and the state,
// lists it with the time range of its pointers, and reports whether there was one.
func (rp *repairer) dropMissing(segs map[uint64]held) (bool, error) {
	dropped := false
	for _, id := range slices.Sorted(maps.Keys(segs)) {
		h := segs[id]
		_, err := rp.statSegment(h.key, id, h.seg.File)
		if err == nil {
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if err = rp.state.Remove(h.key, id); err != nil {
			return false, err
		}
		delete(segs, id)
		rp.listGone(h)
		dropped = true
	}
	return dropped, nil
}

// listGone lists h, a segment whose file is gone, as removed, and records that the
// stamps of its pointers are lost.
func (rp *repairer) listGone(h held) {
	for _, p := range h.seg.Pointers.All() {
		rp.lose(h.key, p.Last)
	}
	rp.rep.Removed = append(rp.rep.Removed, RepairSegment{
		Key:       h.key,
		Segment:   h.seg.ID,
		file:      h.seg.File,
		TimeRange: h.seg.Pointers.TimeRange(),
	})
}

// Reasons of the extents of data that leave the state because their clock lacks
// stamps.
const (
	untimedReason = "no segment of its clock holds its stamps"
	unsplitReason = "no segment of its clock holds some of its stamps, and its file " +
		"does not show where the samples with stamps start"
)

// dropUntimed takes out of the state, and lists, each sample of data in segs at an
// alignment that no pointer of its clock in segs holds: no read can give it a stamp. It
// keeps such samples at the alignments of a pointer that the repair made, when that
// pointer holds their stamps: a later record of the log, such as a Replace, names the
// alignments that they had before the repair.
func (rp *repairer) dropUntimed(segs map[uint64]held) error {
	stamps := pointersOf(segs, func(h held) bool { return h.key == h.seg.Clock })
	for id, h := range segs {
		if h.key == h.seg.Clock {
			continue
		}
		kept, lost, moved, err := rp.split(h, stamps[h.seg.Clock])
		if err != nil {
			return err
		}
		if len(lost) == 0 && !moved {
			continue
		}
		rp.rep.Untimed = append(rp.rep.Untimed, lost...)
		if err = rp.state.SetPointers(id, kept); err != nil {
			return err
		}
	}
	return nil
}

// pointersOf returns the pointers of each segment of segs that match accepts, by key,
// in rising order of alignment.
func pointersOf(
	segs map[uint64]held,
	match func(h held) bool,
) map[channel.Key][]state.Pointer {
	pointers := make(map[channel.Key][]state.Pointer)
	for _, h := range segs {
		if !match(h) {
			continue
		}
		for _, p := range h.seg.Pointers.All() {
			pointers[h.key] = append(pointers[h.key], p)
		}
	}
	for _, ps := range pointers {
		slices.SortFunc(ps, func(a, b state.Pointer) int {
			return cmp.Compare(a.Alignment, b.Alignment)
		})
	}
	return pointers
}

// split returns the parts of the pointers of h, a segment of data, whose alignments
// stamps hold, the pointers of its clock in rising order of alignment, and the
// extents of the rest. It loses a whole pointer when a block that shows where its
// parts start fails its check. It keeps a part of the rest at the alignments of a
// pointer of the clock that the repair made and that holds its stamps, and reports
// whether it did.
func (rp *repairer) split(
	h held,
	stamps []state.Pointer,
) (kept []state.Pointer, lost []RepairExtent, moved bool, err error) {
	for _, p := range h.seg.Pointers.All() {
		parts := shared(p, stamps)
		if len(parts) == 1 && parts[0].Samples == p.Samples {
			kept = append(kept, p)
			continue
		}
		reason := untimedReason
		err = rp.placeParts(h, p, parts)
		if errors.Is(err, place.ErrCorrupt) {
			parts, reason = nil, unsplitReason
		} else if err != nil {
			return nil, nil, false, err
		}
		// rest starts at the first sample of p that neither list holds.
		rest := state.Pointer{First: p.First, Alignment: p.Alignment, Offset: p.Offset}
		lose := func(next state.Pointer) error {
			if next.Alignment <= rest.Alignment {
				return nil
			}
			n := uint32(next.Alignment - rest.Alignment)
			if reason == untimedReason {
				q, ok, err := rp.realigned(h, p, rest, next)
				if err != nil {
					return err
				}
				if ok {
					kept, moved = append(kept, q), true
					return nil
				}
			}
			lost = append(lost, RepairExtent{
				Key:       h.key,
				Segment:   h.seg.ID,
				file:      h.seg.File,
				Bytes:     telem.Size(next.Offset - rest.Offset),
				Samples:   int64(n),
				TimeRange: rest.First.Range(next.First),
				Reason:    reason,
			})
			return nil
		}
		for _, part := range parts {
			if err = lose(part); err != nil {
				return nil, nil, false, err
			}
			kept, rest = append(kept, part), past(part)
		}
		if err = lose(past(p)); err != nil {
			return nil, nil, false, err
		}
	}
	return kept, lost, moved, nil
}

// realigned returns the part of p from rest to next, at the alignments of a pointer of
// the clock of h that the repair made and that holds its stamps, or false when no such
// pointer holds them.
func (rp *repairer) realigned(
	h held,
	p, rest, next state.Pointer,
) (state.Pointer, bool, error) {
	part, ok, err := rp.rebuiltPart(
		h.seg.Clock,
		uint32(next.Alignment-rest.Alignment),
		rest.First,
		next.First-1,
		rest.Alignment == p.Alignment,
		next.Alignment == past(p).Alignment,
	)
	part.Offset, part.Length = rest.Offset, next.Offset-rest.Offset
	return part, ok, err
}

// past returns the pointer of no sample that follows p.
func past(p state.Pointer) state.Pointer {
	return state.Pointer{
		First:     p.Last + 1,
		Last:      p.Last,
		Alignment: p.Alignment.AddSamples(p.Samples),
		Offset:    p.Offset + p.Length,
	}
}

// shared returns the parts of p whose alignments others hold, the pointers of another
// channel in rising order of alignment. It leaves the bytes of each part empty.
func shared(p state.Pointer, others []state.Pointer) []state.Pointer {
	end := p.Alignment.AddSamples(p.Samples)
	i, _ := slices.BinarySearchFunc(
		others,
		p.Alignment,
		func(q state.Pointer, a telem.Alignment) int {
			return cmp.Compare(q.Alignment.AddSamples(q.Samples), a+1)
		},
	)
	var parts []state.Pointer
	for ; i < len(others) && others[i].Alignment < end; i++ {
		q := others[i]
		q.Offset, q.Length = 0, 0
		to := q.Alignment.AddSamples(q.Samples)
		if q.Alignment <= p.Alignment {
			q.First, q.Alignment = p.First, p.Alignment
		}
		if to >= end {
			q.Last, to = p.Last, end
		}
		q.Samples = uint32(to - q.Alignment)
		if n := len(parts); n > 0 && past(parts[n-1]).Alignment == q.Alignment {
			parts[n-1].Last = q.Last
			parts[n-1].Samples += q.Samples
			continue
		}
		parts = append(parts, q)
	}
	return parts
}

// placeParts sets the bytes of parts, parts of the pointer p of h. It returns an error
// that wraps place.ErrCorrupt when a block that shows where one starts fails its check.
func (rp *repairer) placeParts(h held, p state.Pointer, parts []state.Pointer) error {
	for i, part := range parts {
		from := uint32(part.Alignment - p.Alignment)
		start, err := rp.offsetOf(h.key, h.seg, p, from)
		if err != nil {
			return err
		}
		end, err := rp.offsetOf(h.key, h.seg, p, from+part.Samples)
		if err != nil {
			return err
		}
		parts[i].Offset, parts[i].Length = uint32(start), uint32(end-start)
	}
	return nil
}

// offsetOf returns the stream offset of sample k of p, a pointer of seg, a segment of
// key, or the end of p when k is its sample count. It returns an error that wraps
// place.ErrCorrupt when a block or a trailer that it reads fails its check.
func (rp *repairer) offsetOf(
	key channel.Key,
	seg state.Segment,
	p state.Pointer,
	k uint32,
) (at int64, err error) {
	if k == p.Samples {
		return int64(p.Offset) + int64(p.Length), nil
	}
	if com := files.CommittedOf(rp.r.DB, key, seg); !com.Variable {
		return int64(p.Offset) + int64(k)*density(com.Config), nil
	}
	com, err := rp.readCommitted(key, seg)
	if err != nil {
		return 0, err
	}
	f, err := rp.openSegment(key, seg.ID, seg.File)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return com.SeekFrom(
		segment.NewReader(nil),
		f,
		make([]byte, segment.BlockSize),
		int64(p.Offset),
		k,
	)
}

// listShort lists as unplaced what the file of h of size bytes lacks of the committed
// length of h, with the samples and the time range of the pointers that reach past the
// end of the file.
func (rp *repairer) listShort(h held, size int64) {
	if h.seg.Version != segment.VersionOf(h.seg.DataType) {
		return
	}
	length := int64(h.seg.Length)
	end := files.CommittedOf(rp.r.DB, h.key, h.seg).StreamLength(size)
	if end >= length {
		return
	}
	r := RepairExtent{
		Key:     h.key,
		Segment: h.seg.ID,
		Bytes:   telem.Size(length - end),
		Reason:  fmt.Sprintf(shortReason, end, length),
	}
	for _, p := range h.seg.Pointers.All() {
		if int64(p.Offset)+int64(p.Length) <= end {
			continue
		}
		tr := p.First.Range(p.Last + 1)
		if r.Samples > 0 {
			tr = r.TimeRange.Union(tr)
		}
		r.TimeRange = tr
		r.Samples += int64(p.Samples)
	}
	rp.rep.Unplaced = append(rp.rep.Unplaced, r)
}
