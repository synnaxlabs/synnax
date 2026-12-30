// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state

import (
	"math"
	"slices"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// ErrRefused is returned when a log record or a head breaks a rule of the state.
var ErrRefused = errors.New("refused by the state")

func refuse(format string, args ...any) error {
	return errors.Wrapf(ErrRefused, format, args...)
}

// core is the data of the state and the rules that change it. Only the owner uses it.
type core struct {
	versions set.Set[uint16]
	// version, threshold, block, and pointers are the format version, the freed share,
	// the block size, and the most pointers of the candidate test.
	version   func(dataType uint8) uint16
	threshold float32
	block     int64
	pointers  int
	// packable is that of the Config, or nil, and maxPacked that of the Config, or its
	// default.
	packable  func(dataType uint8) bool
	maxPacked func(n int64) int64
	// takesOld is true when a rewrite takes a version 0 segment that has its checks.
	takesOld bool
	// candidates holds the segments that pass the candidate test.
	candidates candidateSet
	// count counts the publishes of the owner for readers of more than one Channel.
	count    *pubCount
	channels map[uint32]*keyEntry
	segments map[uint64]*segEntry
	// clocks holds the segments of each clock key.
	clocks  map[uint32]set.Set[*segEntry]
	intents set.Set[uint32]
	// sequence is the sequence of the last durable entry.
	sequence uint64
	// limits are the durable limits, below which the state gives out values. reserved
	// holds the limits of the last Reserve appended, above limits while that Reserve
	// waits for its frame.
	limits, reserved Limits
	// keysChanged is true when a key joined or left channels since the owner last
	// published the keys.
	keysChanged bool
	// dead holds the segments that the request in progress took out of the state, with
	// a file left to unlink.
	dead []Dead
	keys set.Set[uint32]
	// gone holds the segments whose files a repair found gone.
	gone set.Set[uint64]
	// drops counts the Drop records applied, and dropped holds the count at the Drop of
	// each key.
	drops   atomic.Uint64
	dropped map[uint32]uint64
	// stretches holds the stretch that the clean close of the last writer session of
	// each clock kept, in memory only. A Drop of the clock clears it.
	stretches map[uint32]Stretch
	// generation is the generation of the log that holds the records that the core
	// applies, or of the head that Open loaded for replayed records. It stamps each
	// kill.
	generation uint64
	// dropKills holds the kills of the keys that a Drop took out of the state.
	dropKills []Kill
	// parted is the generation of the head of the last Parted, or 0 before the first.
	parted uint64
	// parts holds the parts of the last head that Open or Parted gave.
	parts atomic.Pointer[[]Part]
}

// headParts returns the parts of the last head that Open or Parted gave.
func (c *core) headParts() []Part { return *c.parts.Load() }

func newCore(cfg Config) *core {
	c := &core{
		versions:   cfg.Versions,
		version:    cfg.Version,
		threshold:  cfg.Threshold,
		takesOld:   cfg.Version0Rewritable,
		packable:   cfg.Packable,
		maxPacked:  cfg.MaxPacked,
		block:      int64(cfg.Block),
		pointers:   log.ReplacePointers(cfg.EntryLimit),
		candidates: newCandidateSet(),
		count:      &pubCount{},
		channels:   map[uint32]*keyEntry{},
		segments:   map[uint64]*segEntry{},
		clocks:     map[uint32]set.Set[*segEntry]{},
		intents:    set.Set[uint32]{},
		keys:       set.Set[uint32]{},
		gone:       set.Set[uint64]{},
		dropped:    map[uint32]uint64{},
		stretches:  map[uint32]Stretch{},
	}
	if c.maxPacked == nil {
		c.maxPacked = c.padded
	}
	return c
}

func (c *core) channel(key uint32) *keyEntry {
	ch, ok := c.channels[key]
	if !ok {
		ch = &keyEntry{
			next:    Channel{Key: key, PartedLast: telem.TimeStampMin},
			count:   c.count,
			visSpan: noSpan(),
			durSpan: noSpan(),
		}
		c.channels[key] = ch
		c.keysChanged = true
	}
	return ch
}

// addSegment adds s to the segments of c and to those of its clock.
func (c *core) addSegment(s *segEntry) {
	c.segments[s.vis.ID] = s
	timed, ok := c.clocks[s.vis.Clock]
	if !ok {
		timed = set.Set[*segEntry]{}
		c.clocks[s.vis.Clock] = timed
	}
	timed.Add(s)
}

// removeSegment takes s out of the segments of c, out of those of its clock, and out of
// the candidates.
func (c *core) removeSegment(s *segEntry) {
	delete(c.segments, s.vis.ID)
	c.candidates.put(s.vis.ID, candidacy{})
	timed := c.clocks[s.vis.Clock]
	if timed.Remove(s); len(timed) == 0 {
		delete(c.clocks, s.vis.Clock)
	}
}

// apply applies the records of the durable entry of sequence, in order, or returns an
// error that wraps ErrRefused, or log.ErrUnknown for a record this binary does not
// apply. A refused entry may be applied in part.
func (c *core) apply(sequence uint64, records []log.Record) error {
	if sequence != c.sequence+1 {
		return refuse("entry %d follows entry %d", sequence, c.sequence)
	}
	for len(records) > 0 {
		var (
			n   = 1
			err error
		)
		if ts := tombstonesOf(records); len(ts) > 0 {
			n, err = len(ts), c.tombstones(ts)
		} else {
			err = c.record(records[0])
		}
		if err != nil {
			return errors.Wrapf(err, "entry %d", sequence)
		}
		records = records[n:]
	}
	c.sequence = sequence
	return nil
}

func (c *core) record(r log.Record) error {
	switch r := r.(type) {
	case *log.Reserve:
		return c.reserve(r)
	case *log.Create:
		return c.create(r)
	case *log.Commit:
		return c.commit(r)
	case *log.Seal:
		return c.seal(r)
	case *log.Drop:
		return c.drop(r.Key)
	case *log.Restart:
		c.restart()
		return nil
	case *log.Intent:
		return c.intent(r)
	case *log.Tombstone:
		// ReplayEach comes here with a Tombstone that has no other of its key next to
		// it, or that breaks a rule with them.
		return c.tombstones([]*log.Tombstone{r})
	case *log.Check:
		return c.check(r)
	case *log.Replace:
		return c.replace(r)
	case *log.Kept:
		return c.keep(r)
	default:
		return errors.Wrapf(log.ErrUnknown, "the state does not apply a %T record", r)
	}
}

// check turns on the checks of a sealed version 0 segment that now has its check file.
func (c *core) check(r *log.Check) error {
	if err := c.checkCheck(r); err != nil {
		return err
	}
	s := c.segments[r.Segment]
	ch := c.channels[s.key]
	// A part, or a switch in flight that writes one, may hold the record before the
	// check.
	ch.kill(Kill{Key: s.key, Segment: s.vis.ID, Generation: c.generation})
	ch.tag(s, 0)
	s.vis.Checked = true
	ch.reseal(s)
	ch.publish()
	return nil
}

// checkCheck returns an error that wraps ErrRefused when r breaks a rule of a Check.
func (c *core) checkCheck(r *log.Check) error {
	s := c.segments[r.Segment]
	switch {
	case s == nil || !s.dur.created:
		return refuse("check of segment %d, which no create made", r.Segment)
	case s.key != r.Key:
		return refuse("check of segment %d of key %d, which holds key %d", r.Segment,
			r.Key, s.key)
	case s.vis.Version != 0:
		return refuse("check of segment %d, which is not a sealed version 0 segment",
			r.Segment)
	case s.vis.Checked:
		return refuse("check of segment %d, which has its checks", r.Segment)
	}
	return nil
}

func (c *core) reserve(r *log.Reserve) error {
	switch {
	case r.Alignments > uint64(telem.LeadingDomain):
		return refuse("reserve of alignment number limit %d, above %d", r.Alignments,
			telem.LeadingDomain)
	case r.Segments < c.limits.Segments || r.Alignments < c.limits.Alignments:
		return refuse("reserve of limits %d and %d, below %d and %d", r.Segments,
			r.Alignments, c.limits.Segments, c.limits.Alignments)
	}
	c.limits.Segments, c.limits.Alignments = r.Segments, r.Alignments
	c.reserved.Segments = max(c.reserved.Segments, r.Segments)
	c.reserved.Alignments = max(c.reserved.Alignments, r.Alignments)
	return nil
}

func (c *core) create(r *log.Create) error {
	switch s := c.segments[r.Segment]; {
	// A repair skips a refused create, and must never skip one of a newer Core.
	case !c.versions.Contains(r.Version):
		return errors.Wrapf(log.ErrUnknown, "segment %d has format version %d",
			r.Segment, r.Version)
	case r.Segment == 0 || r.Segment >= c.limits.Segments:
		return refuse("create of segment %d, not from 1 to below the limit %d",
			r.Segment, c.limits.Segments)
	case s != nil && s.dur.created:
		return refuse("create of segment %d, which exists", r.Segment)
	case r.Version == 0:
		return refuse("create of segment %d of version 0, which only a conversion "+
			"makes", r.Segment)
	case s != nil && (s.key != r.Key || s.vis.Clock != r.Clock ||
		s.vis.Version != r.Version || s.vis.DataType != r.DataType ||
		s.vis.Unit != r.Unit):
		return refuse("create of segment %d differs from the segment it names",
			r.Segment)
	case s != nil:
		s.dur.created = true
		return nil
	}
	s := &segEntry{key: r.Key, vis: Segment{
		ID:       r.Segment,
		Clock:    r.Clock,
		Version:  r.Version,
		DataType: r.DataType,
		Unit:     r.Unit,
	}, visSpan: noSpan(), dur: durable{created: true, span: noSpan()}}
	c.addSegment(s)
	c.channel(r.Key).insert(s)
	return nil
}

// checkCommit checks the value rules of a Commit that do not depend on its slots.
func (c *core) checkCommit(r *log.Commit) error {
	a := telem.Alignment(r.Alignment)
	switch {
	case len(r.Slots) == 0:
		return refuse("commit with no slot")
	case r.Samples == 0 || r.First > r.Last || (r.Samples == 1 && r.First != r.Last):
		return refuse("commit of %d samples from %d to %d", r.Samples, r.First, r.Last)
	case a.DomainIndex() == 0 || uint64(a.DomainIndex()) >= c.limits.Alignments:
		return refuse("commit of alignment number %d, not from 1 to below the limit %d",
			a.DomainIndex(), c.limits.Alignments)
	case uint64(a.SampleIndex())+uint64(r.Samples)-1 > math.MaxUint32:
		return refuse("commit of %d samples from sample index %d", r.Samples,
			a.SampleIndex())
	}
	return nil
}

func (c *core) commit(r *log.Commit) error {
	if err := c.checkCommit(r); err != nil {
		return err
	}
	clear(c.keys)
	var first *segEntry
	for i, slot := range r.Slots {
		if err := checkOrder(r, i); err != nil {
			return err
		}
		s, err := c.checkSlot(r, slot, first)
		if err != nil {
			return err
		}
		if first == nil {
			first = s
		}
		c.keys.Add(s.key)
	}
	for _, slot := range r.Slots {
		c.growSlot(r, slot)
	}
	return nil
}

// checkSlot checks the rules of slot of r in the durable view, and returns its segment.
// The slot must have the clock of other, a segment of another slot, when that is not
// nil, and a key that c.keys lacks.
func (c *core) checkSlot(
	r *log.Commit,
	slot log.Slot,
	other *segEntry,
) (*segEntry, error) {
	s := c.segments[slot.Segment]
	switch {
	case s == nil || !s.dur.created:
		return nil, refuse("commit names segment %d, which no create made",
			slot.Segment)
	case s.dur.sealed:
		return nil, refuse("commit names segment %d, which is sealed", slot.Segment)
	case other != nil && s.vis.Clock != other.vis.Clock:
		return nil, refuse("commit names segments of clocks %d and %d",
			other.vis.Clock, s.vis.Clock)
	case c.keys.Contains(s.key):
		return nil, refuse("commit names two segments of key %d", s.key)
	}
	first, err := checkGrow(r, slot, s.key, s.dur.pointers, s.dur.length)
	if err != nil {
		return nil, err
	}
	last := telem.TimeStamp(r.Last)
	if p, ok := c.channels[s.key].overlaps(first, last, true, nil); ok {
		return nil, refuse(
			"commit of key %d from %d to %d overlaps its pointer from %d to %d",
			s.key,
			first,
			last,
			p.First,
			p.Last,
		)
	}
	return s, nil
}

// growSlot applies slot of r, which passes checkSlot, to the durable view.
func (c *core) growSlot(r *log.Commit, slot log.Slot) {
	s := c.segments[slot.Segment]
	var p Pointer
	s.dur.pointers, s.dur.span, p = growView(s.dur.pointers, s.dur.span, s.dur.length,
		r, slot)
	ch := c.channels[s.key]
	ch.durSpan = ch.durSpan.cover(p)
	s.dur.length, s.dur.tailCRC = slot.Length, slot.TailCRC
	s.trimCommits(telem.Alignment(r.Alignment).AddSamples(r.Samples))
}

func (c *core) seal(r *log.Seal) error {
	s := c.segments[r.Segment]
	switch {
	case s == nil || !s.dur.created:
		return refuse("seal of segment %d, which no create made", r.Segment)
	case s.dur.sealed:
		return refuse("seal of segment %d, which is sealed", r.Segment)
	case r.Length != s.dur.length || r.TailCRC != s.dur.tailCRC:
		return refuse(
			"seal of segment %d at length %d and tail %#x, not its committed "+
				"%d and %#x",
			r.Segment,
			r.Length,
			r.TailCRC,
			s.dur.length,
			s.dur.tailCRC,
		)
	}
	s.dur.sealed = true
	s.commits = nil
	if s.vis.Sealed && s.vis.Length == s.dur.length {
		s.dur.pointers, s.dur.span = s.vis.Pointers, s.visSpan
	}
	c.testCandidate(s)
	c.bury(s)
	return nil
}

// bury takes s out of the state when it is sealed in the durable view with no durable
// pointer, and gives it to OnDead: its file holds no live byte. It reads only the
// durable view, so replay and the owner bury the same segments.
func (c *core) bury(s *segEntry) {
	if !s.dur.sealed || s.dur.pointers.Len() > 0 {
		return
	}
	ch := c.channels[s.key]
	ch.remove(s)
	c.removeSegment(s)
	c.addDead(Dead{
		Segment:  s.vis.ID,
		Key:      s.key,
		File:     s.vis.File,
		Checked:  s.vis.Checked,
		Sequence: c.sequence + 1,
	})
	ch.publish()
}

// addDead gives d to OnDead with the publish count at the end of this request, in which
// the caller takes the segment out of what readers see.
func (c *core) addDead(d Dead) {
	d.Count = c.endCount()
	c.dead = append(c.dead, d)
}

// endCount opens the publish count of this request, and returns the count at its end,
// from which no Load sees what the request takes out of the published state.
func (c *core) endCount() uint64 {
	c.count.begin()
	return c.count.n.Load() + 1
}

func (c *core) drop(key uint32) error {
	for s := range c.clocks[key] {
		if s.key != key && s.dur.created {
			return refuse("drop of key %d, the clock of segment %d of key %d", key,
				s.vis.ID, s.key)
		}
	}
	c.dropped[key] = c.drops.Add(1)
	delete(c.stretches, key)
	if ch, ok := c.channels[key]; ok {
		c.dropKills = append(
			c.dropKills,
			Kill{Key: key, All: true, Generation: c.generation},
		)
		// The database unlinks the file of each segment once the log covers the Drop
		// and no read may use it.
		for _, s := range ch.segs {
			c.removeSegment(s)
			c.addDead(Dead{
				Segment:  s.vis.ID,
				Key:      key,
				File:     s.vis.File,
				Checked:  s.vis.Checked,
				Sequence: c.sequence + 1,
			})
		}
		delete(c.channels, key)
		c.count.begin()
		ch.pub.Store(nil)
		c.keysChanged = true
	}
	c.intents.Remove(key)
	return nil
}

func (c *core) restart() {
	waited := len(c.candidates.queue)
	for _, s := range c.segments {
		if s.dur.created {
			s.dur.sealed = true
			c.testCandidate(s)
			c.bury(s)
		}
	}
	// The order of a map cannot choose the one to try first.
	slices.Sort(c.candidates.queue[waited:])
}

func (c *core) intent(r *log.Intent) error {
	if r.Cleared {
		if !c.intents.Contains(r.Key) {
			return refuse("intent of key %d cleared, but it has none", r.Key)
		}
		c.intents.Remove(r.Key)
		return nil
	}
	c.intents.Add(r.Key)
	return nil
}
