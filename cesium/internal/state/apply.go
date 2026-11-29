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
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// errRefused is the error of a log record or a head that breaks a rule of the state.
var errRefused = errors.New("refused by the state")

const (
	// progressionVersion is the format version of a sealed clock segment that holds its
	// stamps as progressions. Its pointers keep the offsets of raw stamps, so they end
	// past its length, and no rewrite takes it.
	progressionVersion uint16 = 2
)

func refuse(format string, args ...any) error {
	return errors.Wrapf(errRefused, format, args...)
}

// core is the data of the state and the rules that change it. Only the owner uses it.
type core struct {
	versions set.Set[uint16]
	// version and threshold are the format version and the dead share of the candidate
	// test.
	version   uint16
	threshold float32
	// block is the stream bytes of a block of a segment.
	block int64
	// candidates holds the segments that pass the candidate test.
	candidates set.Set[uint64]
	// count counts the publishes of the owner for readers of more than one Channel.
	count    *pubCount
	channels map[uint32]*chanState
	segments map[uint64]*segState
	// clocks holds the segments of each clock key.
	clocks  map[uint32]set.Set[*segState]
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
	// generation is the generation of the log of the records that the core applies, or
	// of the head before it for replayed records. It stamps each kill.
	generation uint64
	// droppedKills holds the kills of the keys that a Drop took out of the state.
	droppedKills []Kill
	// drops counts the Drop records applied, and dropped holds the count at the Drop of
	// each key.
	drops   atomic.Uint64
	dropped map[uint32]uint64
	// head is the generation of the head whose parts the state reads, which a preload
	// must come from.
	head uint64
	// dropUsers holds, for each key that BeginDrop took, the part records that name it
	// as their clock, for the durable apply of its Drop.
	dropUsers map[uint32][]User
	// dropRecords holds, for each key that BeginDrop took, the part records of the key,
	// whose files its Drop gives to TakeDead.
	dropRecords map[uint32][]Segment
	// putBacks holds the keys with put-back records that a Parted has yet to take out.
	putBacks set.Set[uint32]
	// checked holds, for each segment with visible commits that are not durable yet,
	// the part records that those commits were checked against, which their durable
	// apply checks again. Most segments have none, so the map holds few.
	checked map[uint64][]Segment
}

func newCore(cfg Config) *core {
	return &core{
		versions:    cfg.Versions,
		version:     cfg.Version,
		threshold:   cfg.Threshold,
		block:       int64(cfg.Block),
		candidates:  set.Set[uint64]{},
		count:       &pubCount{},
		channels:    map[uint32]*chanState{},
		segments:    map[uint64]*segState{},
		clocks:      map[uint32]set.Set[*segState]{},
		intents:     set.Set[uint32]{},
		keys:        set.Set[uint32]{},
		dropped:     map[uint32]uint64{},
		dropUsers:   map[uint32][]User{},
		dropRecords: map[uint32][]Segment{},
		checked:     map[uint64][]Segment{},
	}
}

func (c *core) channel(key uint32) *chanState {
	ch, ok := c.channels[key]
	if !ok {
		ch = &chanState{key: key, count: c.count}
		c.channels[key] = ch
		c.keysChanged = true
	}
	return ch
}

// addSegment adds s to the segments of c and to those of its clock.
func (c *core) addSegment(s *segState) {
	c.segments[s.vis.ID] = s
	timed, ok := c.clocks[s.vis.Clock]
	if !ok {
		timed = set.Set[*segState]{}
		c.clocks[s.vis.Clock] = timed
	}
	timed.Add(s)
}

// checkClocks panics when the segments of the clocks of c are not the segments of c by
// their clock. It checks only in a build with the invariants or race tag.
func (c *core) checkClocks() {
	if !invariants.Enabled {
		return
	}
	n := 0
	for clock, timed := range c.clocks {
		for s := range timed {
			if c.segments[s.vis.ID] != s || s.vis.Clock != clock {
				panic(errors.Newf(
					"state: clock %d holds segment %d, which the state does not hold "+
						"on that clock",
					clock,
					s.vis.ID,
				))
			}
			n++
		}
	}
	if n != len(c.segments) {
		panic(errors.Newf(
			"state: the clocks hold %d segments, and the state %d",
			n,
			len(c.segments),
		))
	}
}

// removeSegment takes s out of the segments of c and out of those of its clock.
func (c *core) removeSegment(s *segState) {
	delete(c.segments, s.vis.ID)
	c.candidates.Remove(s.vis.ID)
	timed := c.clocks[s.vis.Clock]
	if timed.Remove(s); len(timed) == 0 {
		delete(c.clocks, s.vis.Clock)
	}
}

// apply applies the records of the durable entry of sequence, in order, or returns an
// error that wraps errRefused, or log.ErrUnknown for a record this binary does not
// apply. A refused entry may be applied in part.
func (c *core) apply(sequence uint64, records []log.Record, pre []Preload) error {
	if sequence != c.sequence+1 {
		return refuse("entry %d follows entry %d", sequence, c.sequence)
	}
	for _, r := range records {
		if err := c.record(r, pre); err != nil {
			return errors.Wrapf(err, "entry %d", sequence)
		}
	}
	c.sequence = sequence
	return nil
}

func (c *core) record(r log.Record, pre []Preload) error {
	switch r := r.(type) {
	case *log.Reserve:
		return c.reserve(r)
	case *log.Create:
		return c.create(r)
	case *log.Commit:
		return c.commit(r, pre)
	case *log.Seal:
		return c.seal(r)
	case *log.Drop:
		return c.drop(r.Key, pre)
	case *log.Restart:
		c.restart()
		return nil
	case *log.Intent:
		return c.intent(r)
	case *log.Tombstone:
		return c.tombstone(r, pre)
	case *log.Replace:
		return c.replace(r)
	case *log.Kept:
		return c.keep(r)
	default:
		return errors.Wrapf(log.ErrUnknown, "the state does not apply a %T record", r)
	}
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
	case r.Segment == 0 || r.Segment >= c.limits.Segments:
		return refuse("create of segment %d, not from 1 to below the limit %d",
			r.Segment, c.limits.Segments)
	case s != nil && s.dur.created:
		return refuse("create of segment %d, which exists", r.Segment)
	case !c.versions.Contains(r.Version):
		return errors.Wrapf(log.ErrUnknown, "segment %d has format version %d",
			r.Segment, r.Version)
	case s != nil && (s.key != r.Key || s.vis.Clock != r.Clock ||
		s.vis.Version != r.Version || s.vis.DataType != r.DataType):
		return refuse("create of segment %d differs from the segment it names",
			r.Segment)
	case s != nil:
		s.dur.created = true
		return nil
	}
	s := &segState{key: r.Key, vis: Segment{
		ID:       r.Segment,
		Clock:    r.Clock,
		Version:  r.Version,
		DataType: r.DataType,
	}, dur: durable{created: true}}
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

func (c *core) commit(r *log.Commit, pre []Preload) error {
	if err := c.checkCommit(r); err != nil {
		return err
	}
	first, last := telem.TimeStamp(r.First), telem.TimeStamp(r.Last)
	clear(c.keys)
	var clock uint32
	for i, slot := range r.Slots {
		s := c.segments[slot.Segment]
		switch {
		case i > 0 && slot.Segment <= r.Slots[i-1].Segment:
			return refuse("commit slot %d names segment %d, not above segment %d", i,
				slot.Segment, r.Slots[i-1].Segment)
		case s == nil || !s.dur.created:
			return refuse("commit names segment %d, which no create made", slot.Segment)
		case s.dur.sealed:
			return refuse("commit names segment %d, which is sealed", slot.Segment)
		case i > 0 && s.vis.Clock != clock:
			return refuse("commit names segments of clocks %d and %d", clock,
				s.vis.Clock)
		case c.keys.Contains(s.key):
			return refuse("commit names two segments of key %d", s.key)
		case slot.Length <= s.dur.length:
			return refuse("commit gives segment %d length %d, not above %d",
				slot.Segment, slot.Length, s.dur.length)
		}
		err := checkGrow(slot.Segment, s.key, s.dur.pointers, r, s.dur.length,
			slot.Length)
		if err != nil {
			return err
		}
		if p, ok := c.durableOverlap(s, first, last, pre); ok {
			return refuse(
				"commit of key %d from %d to %d overlaps its pointer from %d "+
					"to %d",
				s.key,
				first,
				last,
				p.First,
				p.Last,
			)
		}
		clock = s.vis.Clock
		c.keys.Add(s.key)
	}
	for _, slot := range r.Slots {
		s := c.segments[slot.Segment]
		p, extended := grow(s.dur.pointers, telem.Alignment(r.Alignment), first, last,
			s.dur.length, slot.Length, r.Samples)
		s.dur.pointers = extend(s.dur.pointers, p, extended, true)
		s.dur.length, s.dur.tailCRC = slot.Length, slot.TailCRC
		if s.dur.length == s.vis.Length {
			delete(c.checked, s.vis.ID)
			ch := c.channels[s.key]
			ch.pending = slices.DeleteFunc(ch.pending, func(o *segState) bool {
				return o == s
			})
		}
	}
	return nil
}

// durableOverlap returns the first durable pointer of the key of s that shares a stamp
// with [first, last]. It reads the part records that the visible commits of s
// preloaded, and those of the key in pre.
func (c *core) durableOverlap(
	s *segState,
	first, last telem.TimeStamp,
	pre []Preload,
) (Pointer, bool) {
	return c.channels[s.key].overlapsDurable(
		first,
		last,
		c.checked[s.vis.ID],
		recordsOf(pre, s.key),
	)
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
	if s.vis.Sealed && s.vis.Length == s.dur.length {
		s.dur.pointers = s.vis.Pointers
	}
	c.test(s)
	c.bury(s)
	return nil
}

// test adds s to the candidates when it is sealed in the durable view, untagged, of the
// format version of new segments, and its Replace fits in a frame, and either a rewrite
// of its live bytes, padded to whole blocks, frees more than the threshold of its
// length, or it is a candidate of encoding. It takes s out when not. A segment that a
// part holds gets no test until a Tombstone puts its record back in the head.
func (c *core) test(s *segState) {
	if s.dur.sealed && s.vis.Part == 0 && s.vis.Version == c.version &&
		len(s.dur.pointers) <= log.MaxReplacePointers &&
		(c.reclaimable(s) || c.encodable(s)) {
		c.candidates.Add(s.vis.ID)
		return
	}
	c.candidates.Remove(s.vis.ID)
}

// reclaimable reports whether a rewrite of the live bytes of s, padded to whole blocks,
// frees more than the threshold of its length.
func (c *core) reclaimable(s *segState) bool {
	length := int64(s.dur.length)
	padded := (live(s) + c.block - 1) / c.block * c.block
	return float64(length-padded) > float64(c.threshold)*float64(length)
}

// live returns the live stream bytes of s in the durable view.
func live(s *segState) int64 {
	var n int64
	for _, p := range s.dur.pointers {
		n += int64(p.Length)
	}
	return n
}

// encodable reports whether s is a candidate of encoding as progressions: a sealed,
// untagged clock segment of the format version of new segments, with 2 blocks or more
// live and no Kept mark.
func (c *core) encodable(s *segState) bool {
	return s.dur.sealed && s.vis.Part == 0 && s.vis.Version == c.version &&
		s.key == s.vis.Clock && !s.vis.Kept && live(s) >= 2*c.block
}

// keep marks the segment of r, a candidate of encoding, so that no try encodes it
// again.
func (c *core) keep(r *log.Kept) error {
	s := c.segments[r.Segment]
	if s == nil || !c.encodable(s) {
		return refuse(
			"kept of segment %d, which is no candidate of encoding",
			r.Segment,
		)
	}
	s.vis.Kept = true
	c.test(s)
	return nil
}

// replace takes the old segment of r out of the state, and seals in its place the new
// segment that the entry of r created, with the pointers of r. The copy keeps the time
// range, the alignment, the samples, and the length of each pointer.
func (c *core) replace(r *log.Replace) error {
	old, s := c.segments[r.Old], c.segments[r.New]
	switch {
	case old == nil || !old.dur.sealed:
		return refuse("replace of segment %d, which is not sealed", r.Old)
	case s == nil || !s.dur.created || s.dur.length != 0 || s.holder != nil:
		return refuse("replace of segment %d by %d, which is not a new segment",
			r.Old, r.New)
	case s.key != old.key || s.vis.Clock != old.vis.Clock ||
		s.vis.DataType != old.vis.DataType ||
		(s.vis.Version != old.vis.Version && s.vis.Version != progressionVersion):
		return refuse("replace of segment %d by %d, which differs in key, clock, "+
			"type, or version", r.Old, r.New)
	case s.vis.Version == progressionVersion && !c.encodable(old):
		return refuse("replace of segment %d by the progressions of %d, which is no "+
			"candidate of encoding", r.Old, r.New)
	case !copied(old.dur.pointers, r.Pointers):
		return refuse("replace of segment %d, whose pointers differ from the copy",
			r.Old)
	case !rising(r.Pointers):
		return refuse("replace of segment %d by %d, whose pointers overlap or fall "+
			"out of stream order", r.Old, r.New)
	case s.vis.Version != progressionVersion &&
		end(r.Pointers[len(r.Pointers)-1]) > uint64(r.Length):
		return refuse("replace of segment %d by %d, whose pointers end past its "+
			"length %d", r.Old, r.New, r.Length)
	// A candidate is never in a part, and live and replay name the same candidates,
	// while a part that a switch writes may still take a segment that is none.
	case !c.candidates.Contains(r.Old):
		return refuse("replace of segment %d, which is no candidate of a rewrite",
			r.Old)
	}
	ptrs := make([]Pointer, len(r.Pointers))
	for i, p := range r.Pointers {
		ptrs[i] = Pointer{
			First:     telem.TimeStamp(p.First),
			Last:      telem.TimeStamp(p.Last),
			Alignment: telem.Alignment(p.Alignment),
			Offset:    p.Offset,
			Length:    p.Length,
			Samples:   p.Samples,
		}
	}
	s.dur.sealed, s.dur.length, s.dur.tailCRC, s.dur.pointers = true, r.Length,
		r.TailCRC, ptrs
	s.vis.Sealed, s.vis.Length, s.vis.TailCRC, s.vis.Pointers = true, r.Length,
		r.TailCRC, ptrs
	s.vis.Kept = old.vis.Kept
	old.dur.pointers = nil
	c.bury(old)
	return nil
}

// copied reports whether ptrs, the durable pointers of a segment, and dst, the pointers
// of its copy, name the same ranges at any offsets.
func copied(ptrs []Pointer, dst []log.Pointer) bool {
	return slices.EqualFunc(ptrs, dst, func(p Pointer, q log.Pointer) bool {
		return int64(p.First) == q.First && int64(p.Last) == q.Last &&
			uint64(p.Alignment) == q.Alignment && p.Length == q.Length &&
			p.Samples == q.Samples
	})
}

// rising reports whether ptrs rise in stream order with no overlap.
func rising(ptrs []log.Pointer) bool {
	for i := 1; i < len(ptrs); i++ {
		if uint64(ptrs[i].Offset) < end(ptrs[i-1]) {
			return false
		}
	}
	return true
}

func end(p log.Pointer) uint64 { return uint64(p.Offset) + uint64(p.Length) }

// bury takes s out of the state when it is sealed in the durable view with no durable
// pointer, and gives it to OnDead: its file holds no live byte. It reads only the
// durable view, so replay and the owner bury the same segments.
func (c *core) bury(s *segState) {
	if !s.dur.sealed || len(s.dur.pointers) > 0 {
		return
	}
	ch := c.channels[s.key]
	ch.remove(s.vis.ID)
	c.removeSegment(s)
	c.addDead(Dead{Segment: s.vis.ID, Key: s.key, Sequence: c.sequence + 1})
	ch.publish()
}

// addDead gives d to OnDead with the publish count at the end of this request, in which
// the caller takes the segment out of what readers see.
func (c *core) addDead(d Dead) {
	d.Count = c.endCount()
	c.dead = append(c.dead, d)
}

// endCount opens the count of publishes for this request, and returns the count at its
// end, from which no Load sees what the request takes out of what readers see.
func (c *core) endCount() uint64 {
	c.count.begin()
	return c.count.n.Load() + 1
}

func (c *core) drop(key uint32, pre []Preload) error {
	users := usersOf(pre, key)
	if users == nil {
		users = c.dropUsers[key]
	}
	delete(c.dropUsers, key)
	records := recordsOf(pre, key)
	if records == nil {
		records = c.dropRecords[key]
	}
	delete(c.dropRecords, key)
	// A segment that a part holds counts through its record in users.
	for s := range c.clocks[key] {
		if s.key != key && s.dur.created && s.vis.Part == 0 {
			return refuse("drop of key %d, the clock of segment %d of key %d", key,
				s.vis.ID, s.key)
		}
	}
	for _, u := range users {
		// The records of a key that a Drop took out are dead.
		if u.Key != key && c.channels[u.Key] != nil {
			return refuse("drop of key %d, the clock of segment %d of key %d", key,
				u.Segment.ID, u.Key)
		}
	}
	c.dropped[key] = c.drops.Add(1)
	if ch, ok := c.channels[key]; ok {
		// A head names a key only while it holds a durable segment or parts, so a
		// replayed Drop of any other key finds no state of it.
		if ch.oldest != 0 || slices.ContainsFunc(ch.segs, func(s *segState) bool {
			return s.dur.created
		}) {
			c.droppedKills = append(
				c.droppedKills,
				Kill{Key: key, All: true, Generation: c.generation},
			)
		}
		// The database unlinks the file of each segment once the log covers the Drop
		// and no read may use it. A record whose segment the state holds goes with that
		// segment.
		for _, rec := range records {
			if _, held := c.segments[rec.ID]; !held {
				c.addDead(Dead{Segment: rec.ID, Key: key, Sequence: c.sequence + 1})
			}
		}
		for _, s := range ch.segs {
			c.removeSegment(s)
			c.addDead(Dead{Segment: s.vis.ID, Key: key, Sequence: c.sequence + 1})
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
	for _, s := range c.segments {
		if s.dur.created && !s.dur.sealed {
			s.dur.sealed = true
			c.test(s)
			c.bury(s)
		}
	}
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
