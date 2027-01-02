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
	"context"
	"maps"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/files"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// repairGaps rebuilds each gap of the walk in log order: it places the orphans of the
// gap, rebuilds its extents, and applies the entries up to the next gap, each record
// alone. Then it compares the state with the files.
func (rp *repairer) repairGaps(ctx context.Context) error {
	for k, g := range rp.r.gaps {
		if err := rp.adopt(g.generation); err != nil {
			return err
		}
		segs := rp.r.headless.with(rp.heldSegments())
		placed, err := rp.place(segs)
		if err != nil {
			return err
		}
		p, err := rp.rebuild(segs, placed)
		if err != nil {
			return err
		}
		if err = rp.apply(g.last, placed, &p); err != nil {
			return err
		}
		rp.rep.Rebuilt = append(rp.rep.Rebuilt, p.rebuilt...)
		rp.rep.Unplaced = append(listedAgain(rp.rep.Unplaced, p.spans), p.unplaced...)
		rp.rep.Tails = append(listedAgain(rp.rep.Tails, p.spans), p.tails...)
		rp.losePlan(p)
		next, after := newLater(), newLater()
		if _, _, err = rp.r.walk(
			ctx,
			func(gap int, sequence uint64, records []log.Record) error {
				if gap == k+1 {
					if err := rp.adopt(rp.r.Gen); err != nil {
						return err
					}
					return rp.replayEach(sequence, records)
				}
				if gap == k+2 {
					next.add(records)
				}
				if gap > k+1 {
					after.add(records)
				}
				return nil
			},
		); err != nil {
			return err
		}
		rp.gap, rp.after = next, after
	}
	if err := rp.adopt(math.MaxUint64); err != nil {
		return err
	}
	if len(rp.r.gaps) == 0 && len(rp.rep.BadParts) > 0 {
		// No gap listed the files that only a bad part names.
		if _, err := rp.orphans(rp.heldSegments()); err != nil {
			return err
		}
	}
	if err := rp.checkFiles(); err != nil {
		return err
	}
	rp.listLostUnits()
	rp.revive()
	return nil
}

// lose records that clock lost stamps up to last, which the repair does not place.
func (rp *repairer) lose(clock channel.Key, last telem.TimeStamp) {
	if old, ok := rp.lastLost[clock]; !ok || old < last {
		rp.lastLost[clock] = last
	}
}

// losePlan records the stamps of each clock in the gap of p that p does not place.
func (rp *repairer) losePlan(p plan) {
	for key := range p.gone {
		rp.lose(key, telem.TimeStampMax)
	}
	rebuilt := make(map[uint64]int64, len(p.rebuilt))
	for _, r := range p.rebuilt {
		rebuilt[r.Segment] = r.Samples
	}
	for _, s := range p.spans {
		whole := s.closed && s.reason == "" && rebuilt[s.cfg.ID] == s.want
		if s.clock() && !whole {
			rp.lose(s.key, s.next-1)
		}
	}
}

// loseCommit records the stamps of c, a Commit of records that the state leaves out in
// whole or in part, when the state does not hold each of them.
func (rp *repairer) loseCommit(records []log.Record, c *log.Commit) {
	clock, _, _ := rp.clockOfCommit(records, c)
	if rp.heldSamples(clock, telem.Alignment(c.Alignment), c.Samples) < c.Samples {
		rp.lose(clock, telem.TimeStamp(c.Last))
	}
}

// listedAgain returns extents without each extent of an earlier gap that left its
// bytes past the state, which the gap of spans lists again when it holds a span of its
// segment: an open extent, or one that a later record ends below its start.
func listedAgain(ranges []RepairExtent, spans []span) []RepairExtent {
	return slices.DeleteFunc(ranges, func(r RepairExtent) bool {
		return (r.Open || r.Reason == lengthReason) &&
			slices.ContainsFunc(
				spans,
				func(s span) bool { return s.cfg.ID == r.Segment },
			)
	})
}

// listLostUnits lists the channel of each segment that the repair gave the unknown unit
// and that still holds a sample.
func (rp *repairer) listLostUnits() {
	for _, id := range rp.unitless {
		if key, seg, ok := rp.state.ReplaySegment(id); ok && seg.Pointers.Len() > 0 {
			rp.rep.LostUnits = append(rp.rep.LostUnits, key)
		}
	}
	slices.Sort(rp.rep.LostUnits)
	rp.rep.LostUnits = slices.Compact(rp.rep.LostUnits)
}

// unitOfCopy returns the unit of the copy that a later Replace makes of segment, and
// false when none does.
func (rp *repairer) unitOfCopy(segment uint64) (uint16, bool) {
	r, ok := rp.after.replaced[segment]
	if !ok {
		return 0, false
	}
	cr, ok := rp.after.created[r.New]
	return cr.Unit, ok
}

// apply puts p into the state in place of the lost entries up to sequence: limits above
// every value of the later entries and of the files, the placed segments, a commit for
// each clock write at a fresh alignment or at the alignment of its copy, and the end of
// the gap of each segment. It moves the extents of a clock write that breaks a rule
// from rebuilt to unplaced, with the rule.
func (rp *repairer) apply(sequence uint64, placed []placement, p *plan) error {
	files, err := rp.fileLimit()
	if err != nil {
		return err
	}
	rb := state.Rebuild{
		Sequence: sequence,
		Limits: state.Limits{
			Segments:   max(rp.all.limits.Segments, files),
			Alignments: rp.all.limits.Alignments,
		},
	}
	for _, pl := range placed {
		c := log.Create{
			Segment:  pl.id,
			Key:      pl.key,
			Clock:    pl.cfg.Clock,
			Version:  segment.VersionOf(pl.cfg.DataType),
			DataType: pl.cfg.DataType,
		}
		// The checksums that place a file do not cover its unit. Stamps have none.
		if pl.key != pl.cfg.Clock {
			var ok bool
			if c.Unit, ok = rp.unitOfCopy(pl.id); !ok {
				c.Unit = telem.UnknownUnit
				rp.unitless = append(rp.unitless, pl.id)
			}
		}
		rb.Creates = append(rb.Creates, c)
	}
	ends := make(map[uint64]int64)
	for _, g := range p.groups {
		rb.Commits = append(rb.Commits, g.lostCommit(ends))
	}
	for _, s := range p.spans {
		end, ok, err := rp.gapEnd(s, ends)
		if err != nil {
			return err
		}
		if ok {
			rb.Ends = append(rb.Ends, end)
		}
	}
	if rp.fresh == 0 {
		rp.fresh = max(
			rb.Limits.Alignments,
			rp.state.ReplaySnapshot().Limits.Alignments,
		)
	}
	unplaced, err := rp.state.Rebuild(rb)
	if err != nil {
		return err
	}
	p.refuse(unplaced)
	return nil
}

// refuse moves the extents of each clock write of p with a piece in pieces from the
// rebuilt extents to the unplaced extents, with the rule of its first such piece.
func (p *plan) refuse(pieces []state.Unplaced) {
	refused := make(map[uint64]error, len(pieces))
	for _, u := range pieces {
		if refused[u.Segment] == nil {
			refused[u.Segment] = u.Reason
		}
	}
	for _, g := range p.groups {
		var reason error
		for _, s := range g.spans() {
			if reason = refused[s.cfg.ID]; reason != nil {
				break
			}
		}
		if reason == nil {
			continue
		}
		for _, s := range g.spans() {
			i := slices.IndexFunc(p.rebuilt, func(r RepairExtent) bool {
				return r.Key == s.key && r.Segment == s.cfg.ID
			})
			r := p.rebuilt[i]
			r.TimeRange, r.Reason = telem.TimeRange{}, reason.Error()
			p.rebuilt = slices.Delete(p.rebuilt, i, i+1)
			p.unplaced = append(p.unplaced, r)
		}
	}
}

// gapEnd returns the length and the tail checksum of the segment of s at the end of its
// gap, and false when the gap adds no byte to the segment, which keeps both. ends holds
// the end of the rebuilt samples of each segment. A later record ends a closed span. A
// span whose samples do not end where that record does ends at its length, so a later
// Commit breaks a rule. An open span ends at its rebuilt samples.
func (rp *repairer) gapEnd(s span, ends map[uint64]int64) (log.Slot, bool, error) {
	later, crc, _ := rp.after.end(s.cfg.ID)
	length := s.bound
	switch {
	case s.reason == lengthReason:
		length = s.start
	case s.reason == walkReason:
		length = later
	case !s.closed:
		length = max(s.start, ends[s.cfg.ID])
	}
	if length == s.start {
		return log.Slot{}, false, nil
	}
	slot := log.Slot{Segment: s.cfg.ID, Length: uint32(length)}
	var err error
	switch {
	case s.copied:
		// The file is gone, so no record writes to it, and its checksum is unknown.
	case s.closed && length == later:
		slot.TailCRC = crc
	case s.closed && s.samples < s.want && length%segment.BlockSize > 0:
		// A block of the span fails its check. A checksum of the bytes on disk could
		// pass it.
	default:
		slot.TailCRC, err = rp.tailCRC(s.key, s.cfg, length)
	}
	return slot, true, err
}

// tailCRC returns the running checksum of the segment of key with cfg at stream length
// length.
func (rp *repairer) tailCRC(
	key channel.Key,
	cfg segment.Config,
	length int64,
) (crc uint32, err error) {
	f, err := rp.openSegment(key, cfg.ID, 0)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return cfg.TailCRC(f, length)
}

// fileLimit returns one above the identity in the name of each segment file of a
// channel directory, under any suffix.
func (rp *repairer) fileLimit() (uint64, error) {
	keys, err := names.ListDirs(rp.fs)
	if err != nil {
		return 0, err
	}
	var limit uint64
	for _, key := range keys {
		infos, err := rp.fs.List(names.Dir(key))
		if err != nil {
			return 0, err
		}
		for _, info := range infos {
			hex, _, ok := strings.Cut(info.Name(), ".seg")
			if id, isID := names.ParseNumber(hex, ""); ok && isID {
				limit = max(limit, id+1)
			}
		}
	}
	return limit, nil
}

// replayEach applies the records of the entry of sequence after a bad frame, as
// replayCopies does. It lists those that break a rule, and lists as unplaced the bytes
// of each slot of a Commit that the state leaves out, unless their file is gone, as
// when a later delete took the whole segment. A Reserve below the limits of the rebuild
// is not listed: the rebuild raised the limits above every later Reserve. Neither is a
// Tombstone of a key whose every segment is in a later part, which holds what it left.
func (rp *repairer) replayEach(sequence uint64, records []log.Record) error {
	records, stale, err := rp.retake(records)
	if err != nil {
		return err
	}
	skipped, err := rp.replayCopies(sequence, records, stale)
	if err != nil {
		return err
	}
	for _, s := range skipped {
		if r, ok := s.Record.(*log.Reserve); ok &&
			r.Segments <= rp.all.limits.Segments &&
			r.Alignments <= rp.all.limits.Alignments {
			continue
		}
		if t, ok := s.Record.(*log.Tombstone); ok && rp.r.headless.later(t.Key) &&
			len(rp.state.ReplaySegments(t.Key)) == 0 {
			continue
		}
		r := recordOf(sequence, s.Record)
		r.Reason = staleReason
		if s.Reason != nil {
			r.Reason = s.Reason.Error()
		}
		rp.rep.Skipped = append(rp.rep.Skipped, r)
		c, ok := s.Record.(*log.Commit)
		if !ok {
			continue
		}
		rp.loseCommit(records, c)
		for _, p := range s.Pieces {
			key, ok := rp.dead[p.Segment]
			if !ok {
				key, _, _ = rp.state.ReplaySegment(p.Segment)
			}
			_, err = rp.statSegment(key, p.Segment, 0)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			reason := staleReason
			if p.Reason != nil {
				reason = p.Reason.Error()
			}
			rp.rep.Unplaced = append(rp.rep.Unplaced, RepairExtent{
				Key:       key,
				Segment:   p.Segment,
				Bytes:     telem.Size(p.Length),
				Samples:   int64(c.Samples),
				TimeRange: r.TimeRange,
				Reason:    reason,
			})
		}
	}
	return nil
}

// replayCopies applies records with ReplayEach, which skips each record of stale, and
// returns the skipped records. First it marks gone the old segment of each Replace
// whose old file is gone, and makes stale each such Replace whose copy fails its
// checks. Then it gives each skipped copy the reason that it fails, and lists the
// copies.
func (rp *repairer) replayCopies(
	sequence uint64,
	records, stale []log.Record,
) ([]state.Skipped, error) {
	copies, err := rp.goneCopies(records)
	if err != nil {
		return nil, err
	}
	for _, c := range copies {
		rp.state.Gone(c.r.Old)
		if c.fails != nil {
			stale = append(stale, c.r)
		}
	}
	skipped, err := rp.state.ReplayEach(sequence, records, stale...)
	if err != nil {
		return nil, err
	}
	for i, s := range skipped {
		if r, ok := s.Record.(*log.Replace); ok && copies[r] != nil {
			skipped[i].Reason = cmp.Or(s.Reason, copies[r].fails)
		}
	}
	rp.listCopies(copies, skipped)
	return skipped, nil
}

// Reasons that the copy of a Replace whose old segment has no file does not take the
// pointers of the Replace.
var (
	errCopyFails = errors.New("the blocks of its copy fail their checks")
	errCopyGone  = errors.New("the file of its copy is gone")
)

// goneCopy is a Replace whose old segment has no file, and whose copy a Create earlier
// in its entry makes.
type goneCopy struct {
	r   *log.Replace
	key channel.Key
	// old is the old segment, when the state holds it.
	old  state.Segment
	held bool
	// fails is the reason that the copy cannot take the pointers of r, or nil.
	fails error
}

// goneCopies returns each Replace of records whose old segment has no file, by its
// record. A copy whose file is gone and that no later Replace copies, or whose blocks
// fail their checks for the length and the tail checksum of the Replace, fails.
func (rp *repairer) goneCopies(
	records []log.Record,
) (map[*log.Replace]*goneCopy, error) {
	out := make(map[*log.Replace]*goneCopy)
	for i, rec := range records {
		r, ok := rec.(*log.Replace)
		if !ok {
			continue
		}
		cr, ok := createOf(records[:i], r.New)
		if !ok {
			continue
		}
		c := &goneCopy{r: r, key: cr.Key}
		var key uint32
		if key, c.old, c.held = rp.state.ReplaySegment(r.Old); c.held && key != cr.Key {
			continue
		}
		_, err := rp.statSegment(c.key, r.Old, c.old.File)
		if !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return nil, err
			}
			continue
		}
		if c.fails, err = rp.checkCopy(cr, r); err != nil {
			return nil, err
		}
		if errors.Is(c.fails, errCopyGone) && rp.after.replaced[r.New] != nil {
			// A later Replace copies the copy, so the copy holds the samples until
			// then.
			c.fails = nil
		}
		out[r] = c
	}
	return out, nil
}

// createOf returns the first Create of records that makes segment, and false when none
// does.
func createOf(records []log.Record, segment uint64) (*log.Create, bool) {
	for _, rec := range records {
		if c, ok := rec.(*log.Create); ok && c.Segment == segment {
			return c, true
		}
	}
	return nil, false
}

// checkCopy returns the reason that the copy that cr makes fails the blocks that r
// states, or nil when they pass.
func (rp *repairer) checkCopy(cr *log.Create, r *log.Replace) (fails, err error) {
	key := cr.Key
	f, err := rp.openSegment(key, r.New, 0)
	if errors.Is(err, os.ErrNotExist) {
		return errCopyGone, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	cfg := files.CommittedOf(rp.r.DB, key, segmentOfCopy(cr, r)).Config
	length := int64(r.Length)
	end, err := checkedEnd(f, key, cfg, 0, length, r.TailCRC, true)
	if err != nil || end == length {
		return nil, err
	}
	return errCopyFails, nil
}

// listCopies lists the old segment of each copy of copies that the state applied, which
// left the state, and the bytes of each copy that skipped holds, whose old segment
// checkFiles takes out.
func (rp *repairer) listCopies(
	copies map[*log.Replace]*goneCopy,
	skipped []state.Skipped,
) {
	reasons := make(map[log.Record]error, len(skipped))
	for _, s := range skipped {
		reasons[s.Record] = s.Reason
	}
	for _, r := range slices.SortedFunc(maps.Keys(copies), func(a, b *log.Replace) int {
		return cmp.Compare(a.Old, b.Old)
	}) {
		c := copies[r]
		reason, refused := reasons[r]
		if !refused {
			if c.held {
				rp.rep.Removed = append(rp.rep.Removed, RepairSegment{
					Key:       c.key,
					Segment:   c.r.Old,
					file:      c.old.File,
					TimeRange: c.old.Pointers.TimeRange(),
				})
			}
			continue
		}
		if errors.Is(reason, errCopyGone) {
			continue
		}
		u := RepairExtent{
			Key:     c.key,
			Segment: c.r.New,
			Bytes:   telem.Size(c.r.Length),
			Reason:  "the copy of a segment whose file is gone: " + reason.Error(),
		}
		for _, p := range c.r.Pointers {
			u.Samples += int64(p.Samples)
			tr := telem.TimeStamp(p.First).Range(telem.TimeStamp(p.Last) + 1)
			if !u.TimeRange.IsZero() {
				tr = u.TimeRange.Union(tr)
			}
			u.TimeRange = tr
		}
		rp.rep.Unplaced = append(rp.rep.Unplaced, u)
	}
}
