// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package store

import (
	"cmp"
	"iter"
	"maps"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Tails holds what the check of the open segments found.
type Tails struct {
	// damaged holds the stream offset where the proved loss of each short segment
	// starts, by clock and segment ID.
	damaged map[channel.Key]map[uint64]int64
	// failed holds the clocks with a segment that the check could not read or could not
	// prove short. No segment on them is cut, since a cut of the clock alone leaves a
	// sample with no stamp.
	failed set.Set[channel.Key]
	// errs holds the causes and the dropped ranges, for the error handler.
	errs []error
}

func (t *Tails) fail(clock channel.Key, err error) {
	t.markFailed(clock)
	t.errs = append(t.errs, err)
}

func (t *Tails) markFailed(clock channel.Key) {
	if t.failed == nil {
		t.failed = set.New[channel.Key]()
	}
	t.failed.Add(clock)
}

// NotResumed marks the clock of seg, a segment that a takeover could not resume, as
// failed, unless t holds a proved loss of seg.
func (t *Tails) NotResumed(seg state.Segment) {
	if _, short := t.damaged[seg.Clock][seg.ID]; !short {
		t.markFailed(seg.Clock)
	}
}

// InspectTail checks the file of s for a torn tail. A failed checksum alone cannot
// prove a tear. Return the boundary, whether the missing data permits a cut, and the
// diagnosis for the handler.
func (e *Engine) InspectTail(
	rd *segment.Reader,
	h *segment.Handle,
	s segment.Committed,
) (int64, bool, error) {
	from, damaged, trailer, err := s.Damage(rd, h)
	if err != nil || !damaged {
		return 0, false, err
	}
	info, err := e.FS.Stat(names.Segment(s.Key, s.ID))
	if err != nil {
		return 0, false, err
	}
	size := info.Size()
	block := s.FileOffset(segment.BlockSize)
	full := size / block * segment.BlockSize
	if size < s.FileOffset(s.Length-1)+1 && full <= from {
		var lost error
		proved := true
		if size%block >= segment.BlockSize {
			// Fixed offsets and a separate checked clock need no bytes from the
			// unprotected block. Its own lengths or stamps cannot prove a cut.
			full += segment.BlockSize
			lost = lostTrailer(full)
			proved = !s.Variable && s.Key != s.Clock
		}
		short := errors.Wrapf(place.ErrCorrupt,
			"short segment %d of channel %d fails its tail check at offset %d",
			s.ID, s.Key, full)
		return full, proved, errors.Join(short, lost)
	}
	if trailer && size < s.FileOffset(from+segment.BlockSize) {
		return 0, false, lostTrailer(from + segment.BlockSize)
	}
	part := "block"
	if trailer {
		part = "block or trailer"
	}
	return 0, false, errors.Wrapf(
		place.ErrCorrupt,
		"%s at stream offset %d failed its check, kept records may be wrong",
		part,
		from,
	)
}

func lostTrailer(at int64) error {
	return errors.Wrapf(place.ErrCorrupt,
		"lost trailer at stream offset %d, kept the block without protection", at)
}

// Add takes seg, whose proved loss starts at stream offset from.
func (t *Tails) Add(seg state.Segment, from int64) {
	if t.damaged == nil {
		t.damaged = make(map[channel.Key]map[uint64]int64)
	}
	if t.damaged[seg.Clock] == nil {
		t.damaged[seg.Clock] = make(map[uint64]int64)
	}
	t.damaged[seg.Clock][seg.ID] = from
}

func (e *Engine) scanTails() Tails {
	var t Tails
	rd := segment.NewReader(nil)
	for key, seg := range e.State.Unsealed() {
		if seg.Length == 0 {
			continue
		}
		h := e.Files.Open(key, seg)
		s := e.Files.Committed(key, seg)
		from, short, err := e.InspectTail(rd, h, s)
		if closeErr := h.Close(); closeErr != nil {
			err, short = errors.Join(err, closeErr), false
		}
		if short {
			t.Add(seg, from)
			t.errs = append(t.errs, err)
		} else if err != nil {
			t.fail(seg.Clock, errors.Wrapf(
				err,
				"the tail of segment %d of channel %d fails its check at Open",
				seg.ID,
				key,
			))
		}
	}
	return t
}

func (e *Engine) repairTails(snapshot *state.Snapshot, t *Tails) []log.Record {
	var records []log.Record
	for _, cut := range e.repairs(snapshot, t) {
		ts, err := e.repairRecords(cut)
		if err != nil {
			t.fail(cut.clock.Key, err)
			continue
		}
		for _, tombstone := range ts {
			records = append(records, tombstone)
		}
	}
	return records
}

// A repair removes the same alignments from each of keys, with the clock last. The
// start stamp can lie in the damage, so a left cut uses the stamp before it.
type repair struct {
	lo, hi     telem.Alignment
	start, end telem.TimeStamp
	inside     bool
	clock      *state.Channel
	keys       []*state.Channel
	// parts holds, for each of keys with parts, the live records in its parts whose
	// pointers reach the stamps of the repair. For the clock it also holds the nearest
	// pointers on each side.
	parts map[channel.Key]*state.Preload
}

// readParts reads the part records of each of the keys of r that its cuts and stamps
// can need. The state holds none of these records. A snapshot gives no part range, so
// it reads the parts that the visible Channel of each key names.
func (e *Engine) readParts(r *repair) error {
	r.parts = make(map[channel.Key]*state.Preload)
	for _, ch := range r.keys {
		pub := e.State.Channel(ch.Key)
		if pub == nil || pub.Oldest == 0 {
			continue
		}
		p := &state.Preload{Neighbors: ch.Key == r.clock.Key}
		if _, err := e.Ckpt.Cache().
			Reaching(p, pub, r.start, r.end-1, false); err != nil {
			return err
		}
		r.parts[ch.Key] = p
	}
	return nil
}

// refuseCut refuses the cut of r when it reaches committed, the time range of the
// commits of a writer.
func (r repair) refuseCut(committed telem.TimeRange) error {
	cut := telem.TimeRange{Start: r.start, End: r.end}
	if committed.Span() <= 0 || !cut.OverlapsWith(committed) {
		return nil
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"cannot repair the damaged tail of clock %d from %d to %d, which holds the "+
			"stamps of samples that the writer committed from %d to %d",
		r.clock.Key,
		r.start,
		r.end,
		committed.Start,
		committed.End,
	)
}

// clockGroup returns the clock of snapshot with key clock, and the keys that it times
// with the clock last. A key times the clock when its segments in the state or the
// records in its parts name it.
func (e *Engine) clockGroup(
	snapshot *state.Snapshot,
	clock channel.Key,
) (*state.Channel, []*state.Channel, error) {
	var idx *state.Channel
	var keys []*state.Channel
	for _, ch := range snapshot.Channels {
		if ch.Key == clock {
			idx = ch
			continue
		}
		times := slices.Contains(ch.Clocks(), clock)
		if pub := e.State.Channel(ch.Key); !times && pub != nil && pub.Oldest != 0 {
			clocks, err := e.Ckpt.Cache().Clocks(pub)
			if err != nil {
				return nil, nil, err
			}
			_, times = slices.BinarySearch(clocks, clock)
		}
		if times {
			keys = append(keys, ch)
		}
	}
	return idx, append(keys, idx), nil
}

// damagedRanges returns the cuts of the damage that damaged holds for the segments of
// keys, which the clock idx times, with idx last. A torn clock cuts every key that it
// times. A torn key that is not a clock is cut alone, except over the replayed Commits
// that held a slot of the clock and a slot in the damage: those cut every key, so that
// a commit that wrote stamps stays whole. A Commit with no slot of the clock wrote
// against stored stamps, so its other keys keep their samples. Where no such Commit is
// left, a gap in one key is the worst result.
func (e *Engine) damagedRanges(
	idx *state.Channel, keys []*state.Channel, damaged map[uint64]int64,
) ([]repair, error) {
	var (
		own = make(map[channel.Key][]repair)
		all []repair
	)
	for _, ch := range keys {
		for seg := range ch.All() {
			from, ok := damaged[seg.ID]
			if !ok {
				continue
			}
			for _, p := range seg.Pointers.All() {
				if int64(p.Offset)+int64(p.Length) <= from {
					continue
				}
				k, _, err := e.sampleBoundary(ch.Key, seg, p, p.Samples, from)
				if err != nil {
					return nil, err
				}
				r := repair{
					lo:     p.Alignment.AddSamples(k),
					start:  p.First,
					inside: k != 0,
					hi:     p.Alignment.AddSamples(p.Samples),
					end:    p.Last + 1,
				}
				if ch.Key == idx.Key {
					all = append(all, r)
					continue
				}
				own[ch.Key] = append(own[ch.Key], r)
				all = e.links.cuts(all, seg.ID, from, r)
			}
		}
	}
	// Each key gets one cut per stretch of its merged ranges, and keys with the same
	// stretch share a repair, in the order of keys.
	var (
		out []repair
		at  = make(map[[2]telem.Alignment]int)
	)
	for _, ch := range keys {
		for _, r := range mergeCuts(append(own[ch.Key], all...)) {
			stretch := [2]telem.Alignment{r.lo, r.hi}
			i, ok := at[stretch]
			if !ok {
				r.clock = idx
				i, at[stretch], out = len(out), len(out), append(out, r)
			} else if out[i].inside && !r.inside {
				out[i].start, out[i].inside = r.start, false
			}
			out[i].keys = append(out[i].keys, ch)
		}
	}
	slices.SortStableFunc(out, func(a, b repair) int { return cmp.Compare(a.lo, b.lo) })
	return out, nil
}

// mergeCuts merges the ranges of one key that overlap or touch, before a stamp is read:
// a lower cut of the clock can invalidate the stamp before the cut of a data key.
func mergeCuts(ranges []repair) []repair {
	ranges = slices.Clone(ranges)
	slices.SortFunc(ranges, func(a, b repair) int {
		if c := cmp.Compare(a.lo, b.lo); c != 0 {
			return c
		}
		return cmpBool(a.inside, b.inside)
	})
	merged := ranges[:0]
	for _, r := range ranges {
		if n := len(merged); n > 0 && r.lo <= merged[n-1].hi {
			last := &merged[n-1]
			last.hi, last.end = max(last.hi, r.hi), max(last.end, r.end)
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

// cmpBool orders false before true.
func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// commitLink is a run of replayed Commits that gave samples to the clock and to a
// segment of another key, one after another in both: the length of that segment after
// the run, and the alignments and stamps of the run.
type commitLink struct {
	length      uint32
	lo, hi      telem.Alignment
	first, last telem.TimeStamp
}

// commitLinks holds, by segment, the replayed Commits that held a slot of an open
// segment of a key that is not a clock, and a slot of its clock. The state keeps only
// pointers, so this is the one proof left of which samples of the other keys a torn
// segment shares a Commit with. One writer gives one run, so the links grow with
// writers, not with Commits.
type commitLinks struct {
	// open and clocks hold, while the log replays, the open segments and those of
	// them that are of a clock.
	open, clocks set.Set[uint64]
	// lengths holds, while the log replays, the length of each open segment that is
	// not of a clock after its last Commit.
	lengths map[uint64]uint32
	of      map[uint64][]commitLink
}

// begin starts the replay on the open segments of the head.
func (l *commitLinks) begin(open iter.Seq2[uint32, state.Segment]) {
	l.open, l.clocks = make(set.Set[uint64]), make(set.Set[uint64])
	l.lengths, l.of = make(map[uint64]uint32), make(map[uint64][]commitLink)
	for key, seg := range open {
		l.create(seg.ID, key == seg.Clock)
	}
}

// replay adds the links of one replayed record.
func (l *commitLinks) replay(rec log.Record) {
	switch r := rec.(type) {
	case *log.Create:
		l.create(r.Segment, r.Key == r.Clock)
	case *log.Seal:
		l.open.Remove(r.Segment)
		l.clocks.Remove(r.Segment)
		delete(l.lengths, r.Segment)
		delete(l.of, r.Segment)
	case *log.Commit:
		linked := slices.ContainsFunc(
			r.Slots,
			func(s log.Slot) bool { return l.clocks.Contains(s.Segment) },
		)
		for _, s := range r.Slots {
			if !l.open.Contains(s.Segment) || l.clocks.Contains(s.Segment) {
				continue
			}
			if linked {
				l.link(s, r)
			}
			l.lengths[s.Segment] = s.Length
		}
	}
}

// link adds the Commit c, which held the slot s and a slot of the clock, to the links
// of the segment of s. It joins c to the last run when c follows it in the alignments
// and no other Commit wrote to the segment since.
func (l *commitLinks) link(s log.Slot, c *log.Commit) {
	lo := telem.Alignment(c.Alignment)
	next := commitLink{
		length: s.Length,
		lo:     lo,
		hi:     lo.AddSamples(c.Samples),
		first:  telem.TimeStamp(c.First),
		last:   telem.TimeStamp(c.Last),
	}
	links := l.of[s.Segment]
	if n := len(links); n > 0 {
		run := &links[n-1]
		if length, ok := l.lengths[s.Segment]; ok && length == run.length &&
			run.hi == next.lo {
			run.length, run.hi, run.last = next.length, next.hi, next.last
			return
		}
	}
	l.of[s.Segment] = append(links, next)
}

// end keeps the links of the segments that stay open after the replay, the only ones
// whose tails a repair can cut.
func (l *commitLinks) end(open iter.Seq2[uint32, state.Segment]) {
	kept := make(map[uint64][]commitLink)
	for _, seg := range open {
		if links, ok := l.of[seg.ID]; ok {
			kept[seg.ID] = links
		}
	}
	l.open, l.clocks, l.lengths, l.of = nil, nil, nil, kept
}

// create marks segment as open, and as of a clock when clock is true.
func (l *commitLinks) create(segment uint64, clock bool) {
	l.open.Add(segment)
	if clock {
		l.clocks.Add(segment)
	}
}

// cuts appends to out the parts of r, a cut of the damage of segment from stream offset
// from on, that linked Commits with samples past from cover, and returns out.
func (l *commitLinks) cuts(
	out []repair,
	segment uint64,
	from int64,
	r repair,
) []repair {
	for _, c := range l.of[segment] {
		lo, hi := max(r.lo, c.lo), min(r.hi, c.hi)
		if int64(c.length) <= from || lo >= hi {
			continue
		}
		cut := repair{lo: lo, hi: hi, start: c.first, end: c.last + 1}
		if lo == r.lo {
			cut.start, cut.inside = r.start, r.inside
		}
		if hi == r.hi {
			cut.end = r.end
		}
		out = append(out, cut)
	}
	return out
}

func (e *Engine) repairs(snapshot *state.Snapshot, t *Tails) []repair {
	var out []repair
	for _, clock := range slices.Sorted(maps.Keys(t.damaged)) {
		if t.failed.Contains(clock) {
			continue
		}
		idx, keys, err := e.clockGroup(snapshot, clock)
		if err != nil {
			t.fail(clock, err)
			continue
		}
		if idx == nil {
			t.fail(clock, errors.Newf("cannot repair missing clock %d", clock))
			continue
		}
		ranges, err := e.damagedRanges(idx, keys, t.damaged[clock])
		if err != nil {
			t.fail(clock, err)
			continue
		}
		for _, r := range ranges {
			if err = e.readParts(&r); err != nil {
				t.fail(clock, err)
				continue
			}
			if r.inside {
				before, err := e.repairStamp(r, r.lo-1)
				if err != nil {
					t.fail(clock, err)
					continue
				}
				r.start = before + 1
			}
			out = append(out, r)
		}
	}
	return out
}

func (e *Engine) sampleBoundary(
	key channel.Key,
	seg *state.Segment,
	p state.Pointer,
	k uint32,
	from int64,
) (uint32, int64, error) {
	h := e.Files.Open(key, *seg)
	s := e.Files.Committed(key, *seg)
	n, off, err := s.Cut(h, int64(p.Offset), p.Samples, k, from)
	if err = errors.Join(err, h.Close()); err != nil {
		return 0, 0, errors.Wrapf(err, "cut of segment %d of channel %d", seg.ID, key)
	}
	return n, off, nil
}

// repairStamp returns the stamp of the clock of r at alignment a.
func (e *Engine) repairStamp(r repair, a telem.Alignment) (telem.TimeStamp, error) {
	ch := r.clock
	for seg := range ch.All() {
		if stamp, ok, err := e.stampIn(ch.Key, seg, a); ok || err != nil {
			return stamp, err
		}
	}
	if p := r.parts[ch.Key]; p != nil {
		for i := range p.Segments {
			stamp, ok, err := e.stampIn(ch.Key, &p.Segments[i], a)
			if ok || err != nil {
				return stamp, err
			}
		}
		// The stamps of a clock rise with its alignments, so a stamp outside the
		// stamps of r ends the nearest pointer before them or starts the one after.
		if b := p.Before; b.Samples != 0 && b.Alignment.AddSamples(b.Samples-1) == a {
			return b.Last, nil
		}
		if n := p.After; n.Samples != 0 && n.Alignment == a {
			return n.First, nil
		}
	}
	return 0, errors.Newf("clock %d holds no stamp at alignment %d", ch.Key, a)
}

// stampIn returns the stamp of clock at alignment a in seg, and false when no pointer
// of seg holds a.
func (e *Engine) stampIn(
	clock channel.Key,
	seg *state.Segment,
	a telem.Alignment,
) (telem.TimeStamp, bool, error) {
	for _, p := range seg.Pointers.All() {
		if a < p.Alignment || a >= p.Alignment.AddSamples(p.Samples) {
			continue
		}
		h := e.Files.Open(clock, *seg)
		s := e.Files.Committed(clock, *seg)
		stamp, err := s.Stamp(
			segment.NewReader(nil),
			h,
			int64(p.Offset),
			int(a-p.Alignment),
		)
		if err = errors.Join(err, h.Close()); err != nil {
			return 0, false, errors.Wrapf(
				err,
				"read stamp of segment %d of channel %d",
				seg.ID,
				clock,
			)
		}
		return telem.TimeStamp(stamp), true, nil
	}
	return 0, false, nil
}

// repairRanges returns the pointers of ch that reach the stamps of r, from the state
// and from the parts of ch, in time order.
func repairRanges(r repair, ch *state.Channel) []state.Range {
	var out []state.Range
	for i := ch.SearchGE(r.start); ; i++ {
		ref, ok := ch.At(i)
		if !ok || ref.Pointer.First >= r.end {
			break
		}
		out = append(out, ref)
	}
	if p := r.parts[ch.Key]; p != nil {
		for i := range p.Segments {
			seg := &p.Segments[i]
			for _, ptr := range seg.Pointers.All() {
				if ptr.Last >= r.start && ptr.First < r.end {
					out = append(out, state.Range{Segment: seg, Pointer: ptr})
				}
			}
		}
		slices.SortFunc(out, func(a, b state.Range) int {
			return cmp.Compare(a.Pointer.First, b.Pointer.First)
		})
	}
	return out
}

// A time range can cover a pointer on another clock. Cut only the matching
// alignments, one pointer at a time, with the clock last. The state takes the
// Tombstones of a key in an entry only from the last range down.
func (e *Engine) repairRecords(r repair) ([]*log.Tombstone, error) {
	var ts []*log.Tombstone
	for _, ch := range r.keys {
		from := len(ts)
		for _, ref := range repairRanges(r, ch) {
			p := ref.Pointer
			if ref.Segment.Clock != r.clock.Key || p.Alignment >= r.hi ||
				p.Alignment.AddSamples(p.Samples) <= r.lo {
				continue
			}
			t, err := e.repairPointer(r, ch.Key, ref)
			if err != nil {
				return nil, err
			}
			ts = append(ts, t)
		}
		slices.Reverse(ts[from:])
	}
	return ts, nil
}

func (e *Engine) repairPointer(
	r repair, key channel.Key, ref state.Range,
) (*log.Tombstone, error) {
	p := ref.Pointer
	t := &log.Tombstone{
		Key: key, Start: int64(max(r.start, p.First)), End: int64(min(r.end, p.Last+1)),
	}
	cut := func(at telem.Alignment, stamp telem.TimeStamp) (*log.Cut, error) {
		_, off, err := e.sampleBoundary(
			key,
			ref.Segment,
			p,
			uint32(at-p.Alignment),
			int64(p.Offset)+int64(p.Length),
		)
		if err != nil {
			return nil, err
		}
		return &log.Cut{
			Segment:   ref.Segment.ID,
			Offset:    uint32(off),
			Alignment: uint64(at),
			Stamp:     int64(stamp),
		}, nil
	}
	var err error
	if p.Alignment < r.lo {
		before := r.start - 1
		if !r.inside {
			if before, err = e.repairStamp(r, r.lo-1); err != nil {
				return nil, err
			}
		}
		if t.Left, err = cut(r.lo, before); err != nil {
			return nil, err
		}
	}
	if p.Alignment.AddSamples(p.Samples) > r.hi {
		after, err := e.repairStamp(r, r.hi)
		if err != nil {
			return nil, err
		}
		if t.Right, err = cut(r.hi, after); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (t *Tails) dropped(cut *log.Tombstone) {
	t.errs = append(t.errs, errors.Wrapf(place.ErrCorrupt,
		"dropped the samples of key %d from %d to %d after a damaged segment",
		cut.Key, cut.Start, cut.End))
}

func (t *Tails) report(e *Engine, records []log.Record) {
	for _, rec := range records {
		if cut, ok := rec.(*log.Tombstone); ok {
			t.dropped(cut)
		}
	}
	if len(t.errs) > 0 {
		e.ErrorHandler(errors.Join(t.errs...))
	}
}

// ReportHeld gives the error handler errs, the errors of the segments that a takeover
// could not resume, and then those of t: as one error when t holds a proved loss, and
// one by one when it holds none.
func (t *Tails) ReportHeld(e *Engine, errs []error) {
	t.errs = append(errs, t.errs...)
	if len(t.damaged) > 0 {
		t.report(e, nil)
		return
	}
	for _, err := range t.errs {
		e.ErrorHandler(err)
	}
}

// regroup reads the clock group of r again, keeping only keys, since a delete may have
// split a pointer while BeginDelete waited for its claim.
func (e *Engine) regroup(r *repair, keys []uint32) error {
	current, err := e.State.Snapshot()
	if err != nil {
		return err
	}
	clock := r.clock.Key
	if r.clock, r.keys, err = e.clockGroup(current, clock); err != nil {
		return err
	}
	if r.clock == nil {
		return errors.Newf("cannot repair missing clock %d", clock)
	}
	r.keys = slices.DeleteFunc(r.keys, func(ch *state.Channel) bool {
		return !slices.Contains(keys, ch.Key)
	})
	return nil
}

// RepairHeld cuts the damaged ranges of t at a takeover by the writer st, whose claims
// do not refuse the cut. It refuses a cut that reaches committed, the time range of the
// commits of st, since the cut would take the stamps of those samples. With no damage,
// it does nothing.
func (e *Engine) RepairHeld(
	st *state.Writer,
	committed telem.TimeRange,
	t *Tails,
) error {
	if len(t.damaged) == 0 {
		return nil
	}
	if !e.Appends.Enter() {
		return ErrDBClosed
	}
	defer e.Appends.Exit()
	count := e.Register()
	defer e.Unregister(count)
	defer e.AskDelete()
	drops := e.State.Drops()
	snapshot, err := e.State.Snapshot()
	if err != nil {
		return err
	}
	for _, r := range e.repairs(snapshot, t) {
		if err := r.refuseCut(committed); err != nil {
			return err
		}
		keys := make([]uint32, len(r.keys))
		for i, ch := range r.keys {
			keys[i] = ch.Key
		}
		d, err := st.BeginDelete(keys, drops, r.start, r.end)
		if err != nil {
			return err
		}
		if err = e.regroup(&r, keys); err != nil {
			return errors.Join(err, d.Release())
		}
		var ts []*log.Tombstone
		if err = e.readParts(&r); err == nil {
			ts, err = e.repairRecords(r)
		}
		if err != nil {
			t.fail(r.clock.Key, err)
			err = d.Release()
		} else {
			err = d.Log(ts)
		}
		if err != nil {
			return err
		}
		for _, cut := range ts {
			t.dropped(cut)
		}
	}
	return nil
}
