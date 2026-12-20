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
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sort"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// The reasons of the extents that a repair does not place.
const (
	twoClocksReason = "its clock has more than one segment with bytes in the gap"
	twoSpansReason  = "its channel has more than one segment with bytes in the gap"
	asideReason     = "a file of its clock that this repair or an earlier one sets " +
		"aside can hold its stamps"
	noClockReason = "its clock has no bytes in the gap"
	openReason    = "no later record ends it, so its count is not known"
	countReason   = "it holds another number of samples than its clock"
	proofReason   = "no later Commit shows that it holds the samples of its clock"
	freeReason    = "a stamp of its clock from before the gap, which no sample of " +
		"its channel uses, can be the stamp of one of its samples"
	unreadReason = "another segment of its clock, which the repair cannot read, can " +
		"hold its stamps"
	riseReason = "the stamps of its clock do not rise inside the pointers " +
		"around them"
	prefixReason = "past the end of the samples that every range of its clock write " +
		"holds in checked blocks"
	cutReason  = "from a block that fails its check"
	tailReason = "the last block of a lost commit, whose checksum was in the bad " +
		"frame"
	lengthReason = "a later record ends it before its length before the bad frame"
	walkReason   = "its samples do not end where a later record ends it"
	// deleteReason takes the key of the channel and the time range of the delete.
	deleteReason = "a later delete of key %d over %s can have taken out these samples"
	// shortReason takes the stream bytes of the file and the committed length.
	shortReason = "its file holds %d of its %d committed bytes"
)

// span is the bytes of a segment in the gap: from its committed length before the bad
// frame on.
type span struct {
	key ChannelKey
	cfg segment.Config
	// start and end bound the bytes of the span in checked blocks, which hold samples
	// samples.
	start, end, samples int64
	// closed is true when a later Commit or Seal ends the span, which then holds want
	// samples up to bound past any block that fails.
	closed      bool
	want, bound int64
	// first is the alignment of the first sample of the span, when proven is true: the
	// first later Commit that names the segment starts want samples past it.
	first  telem.Alignment
	proven bool
	// doubt says why the later Commit does not prove the span, such as a later delete
	// that can have taken out its samples, or is empty.
	doubt string
	// tail is the number of stream bytes past end, in a last block that nothing checks.
	tail int64
	// prev is the last stamp of the pointers of the segment, or TimeStampMin, and next
	// the first stamp of the later Commit that ends it, or TimeStampMax. When the
	// writer of the clock wrote a segment that the gap made, prove sets prev to the
	// last stamp of its key before the gap.
	prev, next telem.TimeStamp
	// reason says why the span holds nothing to place, or is empty.
	reason string
	// copied is true for a span of a clock segment whose file is gone, whose samples
	// its nearest copy holds.
	copied bool
}

func (s span) clock() bool { return s.cfg.Clock == s.key }

func (s span) rangeOf(samples, end int64, reason string) RepairExtent {
	return RepairExtent{
		Key:     s.key,
		Segment: s.cfg.ID,
		Bytes:   telem.Size(end - s.start),
		Samples: samples,
		Open:    !s.closed,
		Reason:  reason,
	}
}

// group is a clock write that a repair rebuilds: the span of a clock, the spans of the
// data that it times, and the samples that each of them holds.
type group struct {
	clock   span
	data    []span
	samples int64
	// reason says why the group places nothing, or is empty.
	reason string
	// ends holds the end of the samples of each span, the clock first.
	ends      []int64
	timeRange telem.TimeRange
}

func (g group) spans() []span { return append([]span{g.clock}, g.data...) }

// lostCommit returns the lost commit of g, and sets in ends the end of the rebuilt
// samples of each segment of g.
func (g group) lostCommit(ends map[uint64]int64) state.LostCommit {
	c := state.LostCommit{
		Samples: uint32(g.samples),
		First:   g.timeRange.Start,
		Last:    g.timeRange.End - 1,
	}
	if g.clock.copied {
		// The pointers of the copy, which a later Replace gives the state, keep the
		// alignments of the segment.
		c.Alignment = g.clock.first
	}
	for i, s := range g.spans() {
		c.Pieces = append(c.Pieces, state.Piece{
			Segment: s.cfg.ID,
			Offset:  uint32(s.start),
			Length:  uint32(g.ends[i] - s.start),
		})
		ends[s.cfg.ID] = g.ends[i]
	}
	return c
}

// plan is what a repair rebuilds of the gap: the span of each segment with bytes in it,
// the clock writes of the spans, and the extents that the report lists.
type plan struct {
	spans                    []span
	groups                   []group
	rebuilt, unplaced, tails []RepairExtent
	// gone holds the key of each open segment whose file is gone and that has no span.
	gone set.Set[ChannelKey]
}

// rebuild returns the plan of the gap: the clock writes that its bytes hold, the
// extents that it places, those that it does not, and the tails that nothing checks.
func (rp *repairer) rebuild(segs map[uint64]held, placed []placement) (plan, error) {
	spans, gone, err := rp.spans(segs, placed)
	if err != nil {
		return plan{}, err
	}
	if err = rp.prove(spans, segs, placed); err != nil {
		return plan{}, err
	}
	var (
		groups  []group
		rebuilt []RepairExtent
	)
	clocks, unplaced, tails := listSpans(spans)
	members, more := rp.pairData(spans, clocks, gone)
	unplaced = append(unplaced, more...)
	for _, key := range slices.Sorted(maps.Keys(clocks)) {
		cs := clocks[key]
		if len(cs) > 1 {
			for _, c := range cs {
				unplaced = append(
					unplaced,
					c.rangeOf(c.samples, c.end, twoClocksReason),
				)
			}
			continue
		}
		g, err := rp.groupOf(cs[0], members[cs[0].cfg.ID])
		if err != nil {
			return plan{}, err
		}
		r, u := g.ranges()
		unplaced = append(unplaced, u...)
		if g.reason == "" {
			groups, rebuilt = append(groups, g), append(rebuilt, r...)
		}
	}
	return plan{
		spans:    spans,
		groups:   groups,
		rebuilt:  rebuilt,
		unplaced: unplaced,
		tails:    tails,
		gone:     gone,
	}, nil
}

// listSpans returns the spans of clocks of spans that hold samples, by key, and lists
// the tails of spans and the bytes of spans that it does not place.
func listSpans(
	spans []span,
) (clocks map[ChannelKey][]span, unplaced, tails []RepairExtent) {
	clocks = make(map[ChannelKey][]span)
	for _, s := range spans {
		if s.tail > 0 {
			tails = append(tails, RepairExtent{
				Key:     s.key,
				Segment: s.cfg.ID,
				Bytes:   telem.Size(s.tail),
				Open:    true,
				Reason:  tailReason,
			})
		}
		if s.closed && s.reason == "" && s.want > s.samples {
			unplaced = append(unplaced, RepairExtent{
				Key:     s.key,
				Segment: s.cfg.ID,
				Bytes:   telem.Size(s.bound - s.end),
				Samples: s.want - s.samples,
				Reason:  cutReason,
			})
		}
		if s.reason != "" {
			unplaced = append(unplaced, s.rangeOf(s.samples, s.end, s.reason))
		} else if s.clock() && s.samples > 0 {
			clocks[s.key] = append(clocks[s.key], s)
		}
	}
	return clocks, unplaced, tails
}

// prove sets the first alignment of each span of spans that a later Commit proves. The
// span then holds every sample of its channel from the last one before the gap, or from
// the start of its stretch when that lies in the gap, up to the Commit. A copied span
// keeps the alignments of its copy. A span of data proves nothing when its clock has,
// or had, another stamp for it. segs holds the segments before the gap, with those of
// later parts, and placed those that the gap made.
func (rp *repairer) prove(
	spans []span,
	segs map[uint64]held,
	placed []placement,
) error {
	keys := set.New[ChannelKey]()
	for _, s := range spans {
		keys.Add(s.key, s.cfg.Clock)
	}
	pointers := pointersOf(segs, func(h held) bool { return keys.Contains(h.key) })
	known := rp.known(segs, placed)
	written := rp.written(known, placed)
	for i := range spans {
		s := &spans[i]
		c := rp.after.named[s.cfg.ID]
		if c == nil || s.copied {
			continue
		}
		next := telem.Alignment(c.Alignment)
		s.first = telem.NewAlignment(next.DomainIndex(), 0)
		for _, p := range pointers[s.key] {
			if end := past(p).Alignment; end <= next {
				s.first = max(s.first, end)
			}
		}
		s.proven = s.closed && int64(next-s.first) == s.want
	}
	lost, err := rp.lostBefore(spans, known, pointers)
	if err != nil {
		return err
	}
	for i := range spans {
		s := &spans[i]
		if s.clock() || !s.proven {
			continue
		}
		if written(*s) {
			for _, p := range pointers[s.key] {
				if past(p).Alignment == s.first {
					s.prev = p.Last
				}
			}
		}
		l := lost[s.cfg.Clock]
		if key, tr, ok := rp.deletedAfter(*s, l); ok {
			s.proven = false
			s.doubt = fmt.Sprintf(deleteReason, key, tr)
		} else if hasFreeStamp(*s, pointers, l.last) {
			s.proven, s.doubt = false, freeReason
		}
	}
	return nil
}

// known maps each segment that the state holds, the gap made, or a Create after the
// first bad frame makes to its key and clock. segs holds the segments before the gap,
// and placed those that the gap made.
func (rp *repairer) known(segs map[uint64]held, placed []placement) map[uint64]held {
	known := make(map[uint64]held, len(segs)+len(placed)+len(rp.all.created))
	for id, c := range rp.all.created {
		known[id] = held{key: c.Key, seg: state.Segment{Clock: c.Clock}}
	}
	maps.Copy(known, segs)
	for _, p := range placed {
		known[p.id] = held{key: p.key, seg: state.Segment{Clock: p.cfg.Clock}}
	}
	return known
}

// namesClock reports whether c names a segment of a clock in known. A Commit is one
// clock write, so that clock is the clock of each of its slots.
func namesClock(c *log.Commit, known map[uint64]held) bool {
	return slices.ContainsFunc(c.Slots, func(s log.Slot) bool {
		h, ok := known[s.Segment]
		return ok && h.key == h.seg.Clock
	})
}

// written returns a test of whether the gap made the segment of a span, and the later
// Commit that ends it also names a segment of its clock. The writer of the clock then
// wrote it, sample by sample, after the samples of its key before the gap. placed
// holds the segments that the gap made.
func (rp *repairer) written(known map[uint64]held, placed []placement) func(span) bool {
	made := set.New[uint64]()
	for _, p := range placed {
		made.Add(p.id)
	}
	return func(s span) bool {
		c := rp.after.named[s.cfg.ID]
		return made.Contains(s.cfg.ID) && c != nil &&
			slices.ContainsFunc(c.Slots, func(sl log.Slot) bool {
				return known[sl.Segment].key == s.cfg.Clock
			})
	}
}

// lostStamps is what the repair knows of the stamps that a clock lost in the gap.
type lostStamps struct {
	// last is the last stamp before start that the clock can have lost in an earlier
	// gap, with a skipped Commit, or in a segment that the repair does not see, or
	// TimeStampMin.
	last telem.TimeStamp
	// start is the first stamp of the clock in the gap. No other stamp of the clock can
	// lie from after up to start.
	after, start telem.TimeStamp
	// known holds the pointers of the clock before the gap, in order of time.
	known []state.Pointer
}

// lostBefore returns what each clock with samples in spans lost. pointers holds the
// pointers of each clock before the gap.
func (rp *repairer) lostBefore(
	spans []span,
	known map[uint64]held,
	pointers map[ChannelKey][]state.Pointer,
) (map[ChannelKey]lostStamps, error) {
	files, gone := rp.unseen(known)
	lost := make(map[ChannelKey]lostStamps)
	for _, s := range spans {
		if !s.clock() || s.samples == 0 {
			continue
		}
		start, _, _, err := rp.clockStamps(s, 1)
		if err != nil {
			return nil, err
		}
		l := lostStamps{
			last:  telem.TimeStampMin,
			after: start,
			start: start,
			known: slices.SortedFunc(
				slices.Values(pointers[s.key]),
				func(a, b state.Pointer) int { return cmp.Compare(a.First, b.First) },
			),
		}
		if last, ok := rp.lastLost[s.key]; ok {
			l.last = last
		}
		hidden := gone
		for _, id := range files[s.key] {
			first, err := rp.firstStamp(s.key, id)
			if err != nil {
				return nil, err
			}
			hidden = hidden || first < start
		}
		if hidden {
			l.last = max(l.last, start-1)
		}
		for _, p := range l.known {
			// The Commit of the gap made the last pointer of the segment longer, so the
			// state allowed no other stamp up to its samples.
			if p.Last == s.prev && past(p).Alignment == s.first {
				l.after = p.Last
			}
		}
		lost[s.key] = l
	}
	return lost, nil
}

// deletedAfter returns the key and the range of the first later delete, of the channel
// of s or of its clock, that can have taken out samples of s, a span of data, on other
// stamps than those that its clock lost, l. Nothing else shows such samples, since
// their stamps are gone too. The samples of s lie after s.prev, and those that the
// segment still holds at its next Commit lie before s.next.
func (rp *repairer) deletedAfter(
	s span,
	l lostStamps,
) (ChannelKey, telem.TimeRange, bool) {
	if slices.ContainsFunc(rp.after.deleted[s.key], func(d deletion) bool {
		return d.timeRange.Start <= l.start && l.start < s.next &&
			d.timeRange.End >= s.next
	}) {
		// The delete also takes out the samples where the repair places them.
		return 0, telem.TimeRange{}, false
	}
	for _, key := range []ChannelKey{s.key, s.cfg.Clock} {
		for _, d := range rp.after.deleted[key] {
			tr := d.timeRange
			end := min(tr.End, l.after)
			if d.order < rp.after.deletesBefore[s.cfg.ID] {
				if tr.End > s.next {
					return key, tr, true
				}
				// The clock can go on over the time that the delete empties.
				end = tr.End
			}
			if l.unknown(max(tr.Start, s.prev+1)) < end {
				return key, tr, true
			}
		}
	}
	return 0, telem.TimeRange{}, false
}

// unknown returns the first time from at on that no pointer of l.known holds.
func (l lostStamps) unknown(at telem.TimeStamp) telem.TimeStamp {
	i := sort.Search(len(l.known), func(i int) bool { return l.known[i].Last >= at })
	for ; i < len(l.known) && l.known[i].First <= at; i++ {
		at = l.known[i].Last + 1
	}
	return at
}

// unseen finds the segments that a later record names and that the repair does not see,
// since the log lost their Create. files holds those with a file, such as one that only
// a later gap names, by key. gone is true when one has no file, as after a delete of
// all its samples, and can be of any clock.
func (rp *repairer) unseen(
	known map[uint64]held,
) (files map[ChannelKey][]uint64, gone bool) {
	files = make(map[ChannelKey][]uint64)
	for id, c := range rp.all.named {
		_, isKnown := known[id]
		_, dead := rp.dead[id]
		key, hasFile := rp.files[id]
		switch {
		case isKnown || dead:
		case hasFile:
			files[key] = append(files[key], id)
		case !gone:
			// A Commit names at most one segment of its clock, so the others are data.
			gone = c == nil || !namesClock(c, known)
		}
	}
	return files, gone
}

// firstStamp returns the first stamp in the file of segment id of clock, or
// TimeStampMin when the file holds none.
func (rp *repairer) firstStamp(clock ChannelKey, id uint64) (telem.TimeStamp, error) {
	info, err := rp.statSegment(clock, id, 0)
	if err != nil {
		return 0, err
	}
	s := span{
		key: clock,
		cfg: segment.Config{
			DB:       rp.r.db,
			ID:       id,
			DataType: uint8(telem.CodeOf(telem.TimestampT)),
			Clock:    clock,
		},
		prev: telem.TimeStampMin,
	}
	s.end = s.cfg.StreamLength(info.Size())
	if s.end < density(s.cfg) {
		return telem.TimeStampMin, nil
	}
	first, _, _, err := rp.clockStamps(s, 1)
	return first, err
}

// hasFreeStamp reports whether the clock of s, a span of data, has a free stamp: one
// from before the gap that has no sample of s.key, and that the lost samples of s can
// belong to. They lie between s.prev and s.next. lost is the last stamp that the clock
// can have lost, which counts too. pointers holds the pointers of both channels before
// the gap, in rising order of alignment.
func hasFreeStamp(
	s span,
	pointers map[ChannelKey][]state.Pointer,
	lost telem.TimeStamp,
) bool {
	if lost > s.prev {
		return true
	}
	data := pointers[s.key]
	var from telem.Alignment
	for _, p := range data {
		if p.Last == s.prev {
			from = past(p).Alignment
		}
	}
	for _, p := range pointers[s.cfg.Clock] {
		if p.Last <= s.prev || p.First >= s.next {
			continue
		}
		if end := past(p).Alignment; p.Alignment < from && from < end {
			p.Alignment, p.Samples = from, uint32(end-from)
		}
		parts := shared(p, data)
		if len(parts) != 1 || parts[0].Samples != p.Samples {
			return true
		}
	}
	return false
}

// pairData returns the spans of data of spans that hold the samples of the span of
// their clock in clocks, by the segment of the clock, and lists those that do not. An
// equal count alone shows nothing, since a commit can leave a channel out: both spans
// must be proven, and no other segment of the clock can hold stamps of the gap that the
// repair cannot read, as one whose key gone holds.
func (rp *repairer) pairData(
	spans []span,
	clocks map[ChannelKey][]span,
	gone set.Set[ChannelKey],
) (members map[uint64][]span, unplaced []RepairExtent) {
	members = make(map[uint64][]span)
	count := make(map[ChannelKey]int)
	// unread holds each clock with a segment whose bytes in the gap hold no checked
	// sample, or whose file is gone.
	unread := gone.Copy()
	for _, s := range spans {
		if s.samples > 0 || s.reason != "" {
			count[s.key]++
		} else if s.clock() && s.want+s.tail > 0 {
			unread.Add(s.key)
		}
	}
	for _, s := range spans {
		if s.reason != "" || s.clock() || s.samples == 0 {
			continue
		}
		reason := ""
		switch cs := clocks[s.cfg.Clock]; {
		case !s.closed:
			reason = openReason
		case len(cs) == 0:
			reason = noClockReason
		case count[s.cfg.Clock] > 1:
			reason = twoClocksReason
		case rp.hasUnrecovered(s.cfg.Clock):
			reason = asideReason
		case !cs[0].closed:
			reason = openReason
		case count[s.key] > 1:
			reason = twoSpansReason
		case cs[0].want != s.want:
			reason = countReason
		case !cs[0].proven || !s.proven:
			reason = cmp.Or(s.doubt, proofReason)
		case unread.Contains(s.cfg.Clock):
			reason = unreadReason
		default:
			members[cs[0].cfg.ID] = append(members[cs[0].cfg.ID], s)
		}
		if reason != "" {
			unplaced = append(unplaced, s.rangeOf(s.samples, s.end, reason))
		}
	}
	return members, unplaced
}

// hasUnrecovered reports whether the repair lists a segment file of key as unrecovered.
func (rp *repairer) hasUnrecovered(key ChannelKey) bool {
	return slices.ContainsFunc(
		rp.rep.Unrecovered,
		func(f RepairFile) bool { return f.Key == key },
	)
}

// groupOf returns the clock write of the span of clock c and the spans of data that
// pair with it: as many samples as each of them holds in checked blocks, when the
// stamps of the clock rise inside the pointers around them, or none.
func (rp *repairer) groupOf(c span, data []span) (group, error) {
	g := group{clock: c, data: data, samples: c.samples}
	for _, d := range data {
		g.samples = min(g.samples, d.samples)
	}
	first, last, rising, err := rp.clockStamps(c, g.samples)
	if err != nil {
		return group{}, err
	}
	if !rising {
		g.samples, g.reason = 0, riseReason
		return g, nil
	}
	g.timeRange = telem.TimeRange{Start: first, End: last + 1}
	for _, s := range g.spans() {
		end, err := rp.endOf(s, g.samples)
		if err != nil {
			return group{}, err
		}
		g.ends = append(g.ends, end)
	}
	return g, nil
}

// ranges returns the rebuilt extents of g, and the extents of its spans that it
// does not place.
func (g group) ranges() (rebuilt, unplaced []RepairExtent) {
	for i, s := range g.spans() {
		if g.reason != "" {
			unplaced = append(unplaced, s.rangeOf(s.samples, s.end, g.reason))
			continue
		}
		r := s.rangeOf(g.samples, g.ends[i], "")
		r.TimeRange = g.timeRange
		rebuilt = append(rebuilt, r)
		if s.samples > g.samples {
			rest := s.rangeOf(s.samples-g.samples, s.end, prefixReason)
			rest.Bytes = telem.Size(s.end - g.ends[i])
			unplaced = append(unplaced, rest)
		}
	}
	return rebuilt, unplaced
}

// spans returns the span of each segment with bytes in the gap, in rising order of
// identity: each open segment of segs with bytes past its committed length, and each
// placed orphan. The span of an open clock segment whose file is gone comes from its
// nearest copy. gone holds the key of each other open segment whose file is gone, which
// has no span.
func (rp *repairer) spans(
	segs map[uint64]held,
	placed []placement,
) (out []span, gone set.Set[ChannelKey], err error) {
	gone = set.New[ChannelKey]()
	add := func(
		key ChannelKey,
		cfg segment.Config,
		start int64,
		prev telem.TimeStamp,
	) error {
		s, ok, err := rp.span(key, cfg, start, prev)
		if ok {
			out = append(out, s)
		}
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(segs)) {
		h := segs[id]
		if h.seg.Sealed || h.seg.Version != segmentVersion {
			continue
		}
		prev := telem.TimeStampMin
		if n := h.seg.Pointers.Len(); n > 0 {
			prev = h.seg.Pointers.At(n - 1).Last
		}
		cfg := committedOf(rp.r.db, h.key, h.seg).Config
		err = add(h.key, cfg, int64(h.seg.Length), prev)
		if errors.Is(err, os.ErrNotExist) {
			s, ok, err := rp.copiedSpan(h, cfg, prev)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				out = append(out, s)
			} else {
				gone.Add(h.key)
			}
			continue
		}
		if err != nil {
			return nil, nil, err
		}
	}
	for _, p := range placed {
		if err = add(p.key, p.cfg, 0, telem.TimeStampMin); err != nil {
			return nil, nil, err
		}
	}
	return out, gone, nil
}

// copiedSpan returns the span of h, an open clock segment whose file is gone, with cfg:
// the samples that one pointer of its nearest copy holds from the end of the last
// pointer of h, up to the first later Commit that names h. The Replace that made the
// copy ends the span. It returns false when h is not a clock, holds no pointer, or the
// copy holds no such sample.
func (rp *repairer) copiedSpan(
	h held,
	cfg segment.Config,
	prev telem.TimeStamp,
) (span, bool, error) {
	n := h.seg.Pointers.Len()
	if h.key != h.seg.Clock || n == 0 {
		return span{}, false, nil
	}
	src, err := rp.sourceOf(h.key, h.seg)
	if err != nil || src.copied == nil {
		return span{}, false, err
	}
	first := past(h.seg.Pointers.At(n - 1)).Alignment
	var samples int64
	for _, p := range src.copied.Pointers {
		start := telem.Alignment(p.Alignment)
		end := start.AddSamples(p.Samples)
		if start.DomainIndex() == first.DomainIndex() && start <= first && first < end {
			samples = int64(end - first)
		}
	}
	c := rp.after.named[h.seg.ID]
	if c != nil && telem.Alignment(c.Alignment).DomainIndex() == first.DomainIndex() {
		samples = min(samples, int64(telem.Alignment(c.Alignment)-first))
	}
	if samples <= 0 {
		return span{}, false, nil
	}
	s := span{
		key:     h.key,
		cfg:     cfg,
		start:   int64(h.seg.Length),
		samples: samples,
		closed:  true,
		want:    samples,
		first:   first,
		proven:  true,
		prev:    prev,
		next:    telem.TimeStampMax,
		copied:  true,
	}
	s.end = s.start + samples*density(cfg)
	s.bound = s.end
	if c != nil {
		s.next = telem.TimeStamp(c.First)
	}
	return s, true, nil
}

// span returns the span of the segment of key with cfg from start, and false when the
// segment has no byte past start. It returns an error that wraps os.ErrNotExist when
// the segment has no file.
func (rp *repairer) span(
	key ChannelKey,
	cfg segment.Config,
	start int64,
	prev telem.TimeStamp,
) (s span, ok bool, err error) {
	f, err := rp.openSegment(key, cfg.ID, 0)
	if err != nil {
		return span{}, false, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return span{}, false, err
	}
	s = span{
		key:   key,
		cfg:   cfg,
		start: start,
		end:   start,
		prev:  prev,
		next:  telem.TimeStampMax,
	}
	// A file shorter than start holds no byte past it.
	stored := cfg.StreamLength(info.Size())
	length, tailCRC := max(start, stored), uint32(0)
	c := rp.after.named[cfg.ID]
	if end, crc, ok := rp.after.end(cfg.ID); ok {
		length, tailCRC, s.closed = end, crc, true
	}
	if c != nil {
		s.next = telem.TimeStamp(c.First)
	}
	switch {
	case length < start:
		s.reason = lengthReason
		return s, true, nil
	case length == start:
		return s, false, nil
	case cfg.Variable && stored < length:
		// A walk of the samples up to length reads bytes that the file lacks.
		s.reason, s.end = walkReason, length
		return s, true, nil
	}
	if s, err = s.measure(f, length, tailCRC, c); err != nil {
		return span{}, false, err
	}
	return s, true, nil
}

// measure returns s with its end, its counts, and its tail, from the bytes of its
// segment in f up to length, the length at the later Commit c when c is not nil.
func (s span) measure(
	f io.ReaderAt,
	length int64,
	tailCRC uint32,
	c *log.Commit,
) (span, error) {
	r := newStreamReader(f, s.key, s.cfg, length)
	checked, err := checkedEnd(f, s.key, s.cfg, s.start, length, tailCRC, s.closed)
	if err != nil {
		return span{}, err
	}
	end := length
	if c != nil {
		if end, err = r.before(s.start, length, int64(c.Samples)); err != nil {
			return span{}, err
		}
		if end < 0 {
			s.reason, s.end = walkReason, length
			return s, nil
		}
	}
	if s.closed {
		if s.want, s.bound, err = r.count(s.start, end); err != nil {
			return span{}, err
		}
		if s.bound < end {
			s.reason, s.end = walkReason, length
			return s, nil
		}
	} else {
		s.tail = length - checked
	}
	if s.samples, s.end, err = r.count(s.start, min(end, checked)); err != nil {
		return span{}, err
	}
	return s, nil
}

// end returns the length and the tail checksum of segment at the first later Commit
// that names it, or at its first later Seal, and false when neither names it.
func (l *later) end(segment uint64) (int64, uint32, bool) {
	if c := l.named[segment]; c != nil {
		i := slices.IndexFunc(c.Slots, func(s log.Slot) bool {
			return s.Segment == segment
		})
		return int64(c.Slots[i].Length), c.Slots[i].TailCRC, true
	}
	if seal := l.sealed[segment]; seal != nil {
		return int64(seal.Length), seal.TailCRC, true
	}
	return 0, 0, false
}

// checkedEnd returns the end of the bytes from start to length of the segment of key in
// f with cfg whose blocks pass their checks: the last block against tailCRC when
// closed, and otherwise only full blocks.
func checkedEnd(
	f io.ReaderAt,
	key ChannelKey,
	cfg segment.Config,
	start, length int64,
	tailCRC uint32,
	closed bool,
) (int64, error) {
	rd := segment.NewReader(nil)
	c := segment.Committed{Config: cfg, Key: key, Length: length, TailCRC: tailCRC}
	buf := make([]byte, segment.BlockSize)
	end := start
	for from := start - start%segment.BlockSize; from < length; from = end {
		limit := min(from+segment.BlockSize, length)
		if limit-from < segment.BlockSize && !closed {
			return end, nil
		}
		err := rd.Read(f, c, buf[:limit-from], from)
		if errors.Is(err, place.ErrCorrupt) {
			return end, nil
		}
		if err != nil {
			return 0, err
		}
		end = limit
	}
	return end, nil
}

// clockStamps returns the first and the last of the first n stamps of the span of clock
// c, and whether they rise inside the pointers around c.
func (rp *repairer) clockStamps(
	c span,
	n int64,
) (first, last telem.TimeStamp, rising bool, err error) {
	src, err := rp.sourceOf(c.key, state.Segment{ID: c.cfg.ID})
	if err != nil {
		return 0, 0, false, err
	}
	start := c.start
	com := segment.Committed{Config: c.cfg, Key: c.key, Length: c.end}
	if src.copied != nil {
		var ok bool
		if start, ok = src.offset(state.Pointer{}, c.first, stampDensity); !ok {
			return 0, 0, false, errors.Newf(
				"the copy of segment %d holds no stamp at alignment %d",
				c.cfg.ID,
				c.first,
			)
		}
		com = committedOf(rp.r.db, c.key, src.seg)
	}
	f, err := rp.openSegment(c.key, src.seg.ID, src.seg.File)
	if err != nil {
		return 0, 0, false, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return c.checkStamps(f, com, start, n)
}

// checkStamps reads n stamps starting at the raw byte offset start. A copy of the
// clock can hold progressions, whose encoded length does not bound that offset.
func (s span) checkStamps(
	f io.ReaderAt,
	com segment.Committed,
	start, n int64,
) (first, last telem.TimeStamp, rising bool, err error) {
	rd := segment.NewReader(nil)
	buf := make([]byte, min(n*stampDensity, segment.BlockSize))
	prev := s.prev
	for i := int64(0); i < n; {
		b := buf[:min(int64(len(buf)), (n-i)*stampDensity)]
		off := start + i*stampDensity
		switch {
		case com.Version == segment.ProgressionVersion:
			err = rd.Stamps(f, com, b, off/stampDensity)
		case off+int64(len(b)) > com.Length:
			return 0, 0, false, errors.Wrapf(io.ErrUnexpectedEOF,
				"read of %d bytes at %d, past %d", len(b), off, com.Length)
		default:
			err = rd.ReadStored(f, com, b, off)
		}
		if err != nil {
			return 0, 0, false, err
		}
		for ; len(b) > 0; b = b[stampDensity:] {
			stamp := telem.TimeStamp(binary.LittleEndian.Uint64(b))
			if stamp <= prev && (i > 0 || prev != telem.TimeStampMin) {
				return 0, 0, false, nil
			}
			if i == 0 {
				first = stamp
			}
			prev = stamp
			i++
		}
	}
	return first, prev, prev < s.next, nil
}

// endOf returns the end of the first n samples of s.
func (rp *repairer) endOf(s span, n int64) (end int64, err error) {
	if !s.cfg.Variable {
		return s.start + n*density(s.cfg), nil
	}
	f, err := rp.openSegment(s.key, s.cfg.ID, 0)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	r := newStreamReader(f, s.key, s.cfg, s.end)
	end = s.start
	for range n {
		if end, err = r.next(end); err != nil {
			return 0, err
		}
	}
	return end, nil
}

// density returns the bytes of a sample of a fixed-density segment with cfg.
func density(cfg segment.Config) int64 {
	return int64(telem.DataTypeCode(cfg.DataType).DataType().Density())
}

// streamReader reads the stream bytes of a segment up to its length as stored, with no
// check, through a buffer of up to one block.
type streamReader struct {
	c   segment.Committed
	f   io.ReaderAt
	rd  *segment.Reader
	buf []byte
	// off is the stream offset of buf.
	off int64
}

func newStreamReader(
	f io.ReaderAt,
	key ChannelKey,
	cfg segment.Config,
	length int64,
) *streamReader {
	return &streamReader{
		c:  segment.Committed{Config: cfg, Key: key, Length: length},
		f:  f,
		rd: segment.NewReader(nil),
	}
}

// at returns the n stream bytes at off, valid until the next call. It returns an error
// that wraps io.ErrUnexpectedEOF for bytes past the length.
func (r *streamReader) at(off int64, n int) ([]byte, error) {
	if off+int64(n) > r.c.Length {
		return nil, errors.Wrapf(
			io.ErrUnexpectedEOF,
			"read of %d bytes at %d, past %d",
			n,
			off,
			r.c.Length,
		)
	}
	if off < r.off || off+int64(n) > r.off+int64(len(r.buf)) {
		size := max(int64(n), min(segment.BlockSize, r.c.Length-off))
		r.buf = slices.Grow(r.buf[:0], int(size))[:size]
		if err := r.rd.ReadStored(r.f, r.c, r.buf, off); err != nil {
			r.buf = r.buf[:0]
			return nil, err
		}
		r.off = off
	}
	return r.buf[off-r.off : off-r.off+int64(n)], nil
}

// next returns the end of the variable-density sample at off, or a value past the
// length when its length does not fit.
func (r *streamReader) next(off int64) (int64, error) {
	if off+4 > r.c.Length {
		return r.c.Length + 1, nil
	}
	b, err := r.at(off, 4)
	if err != nil {
		return 0, err
	}
	return off + 4 + int64(binary.LittleEndian.Uint32(b)), nil
}

// count returns the number of whole samples from start to at most end, and their end.
func (r *streamReader) count(start, end int64) (int64, int64, error) {
	if !r.c.Variable {
		d := density(r.c.Config)
		n := (end - start) / d
		return n, start + n*d, nil
	}
	var n int64
	for at := start; at < end; n++ {
		next, err := r.next(at)
		if err != nil {
			return 0, 0, err
		}
		if next > end {
			return n, at, nil
		}
		at = next
	}
	return n, end, nil
}

// before returns where the last n samples before length start, from samples that start
// at start, or -1 when the samples from start do not end at length.
func (r *streamReader) before(start, length, n int64) (int64, error) {
	if !r.c.Variable {
		at := length - n*density(r.c.Config)
		if at < start {
			return -1, nil
		}
		return at, nil
	}
	var starts []int64
	at := start
	for at < length {
		starts = append(starts, at)
		next, err := r.next(at)
		if err != nil {
			return 0, err
		}
		at = next
	}
	if at != length || int64(len(starts)) < n {
		return -1, nil
	}
	if n == 0 {
		return length, nil
	}
	return starts[int64(len(starts))-n], nil
}
