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
	"math"
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// headerReason is the reason of each log that the walk cannot start from.
const headerReason = "no header of the log passes its check"

// headless is what the walk of a root where no head passes needs.
type headless struct {
	// first is the sequence of the first entry of the oldest log whose header passes.
	first uint64
	// segments holds each segment of the parts, by identity.
	segments map[uint64]partSegment
	// loaded is the switch up to which the state holds the segments of the parts.
	loaded uint64
	// newest holds, by key, the newest switch of a part that holds a segment of the
	// key.
	newest map[channel.Key]uint64
}

// repairHead returns the state at the start of the oldest log whose header passes when
// PickHead failed with err, with a line for each head and part that the repair does not
// load. The walk then starts at that log, and adopt adds the segments of the parts. It
// returns err when a head passes, so err came from its parts, or when no log header
// passes, and an ErrIdentity when the logs name a database other than the held one.
func (r *Recovery) repairHead(err error) (*state.Snapshot, []BadFile, error) {
	bad, lost, lostErr := r.lostHeads()
	if lostErr != nil || !lost {
		return nil, nil, cmp.Or(lostErr, err)
	}
	db, _, lostErr := r.Identity()
	if lostErr != nil || db == 0 {
		return nil, nil, cmp.Or(lostErr, err)
	}
	if db != r.Held {
		return nil, nil, identityError(db, r.Held)
	}
	gen, first, logs, lostErr := r.oldestLog(db)
	if lostErr != nil || gen == 0 {
		return nil, nil, cmp.Or(lostErr, err)
	}
	if len(r.Heads) == 0 {
		bad = []BadFile{{File: checkpoint.Name(gen), Reason: "the head is missing"}}
	}
	segs, limits, parts, lostErr := r.loadParts(db)
	if lostErr != nil {
		return nil, nil, lostErr
	}
	r.DB, r.Head = db, checkpoint.Header{DB: db, Generation: gen}
	newest := make(map[channel.Key]uint64)
	for _, p := range segs {
		newest[p.key] = max(newest[p.key], p.since)
	}
	r.headless = &headless{first: first, segments: segs, newest: newest}
	return &state.Snapshot{Sequence: first - 1, Limits: limits},
		slices.Concat(bad, logs, parts), nil
}

// lostHeads returns a line for each head of r, or false when one passes its checks.
func (r *Recovery) lostHeads() ([]BadFile, bool, error) {
	var bad []BadFile
	for _, g := range r.Heads {
		_, _, err := checkpoint.Read(r.FS, g)
		switch {
		case err == nil:
			return nil, false, nil
		case errors.Is(err, checkpoint.ErrIncomplete), errors.Is(err, place.ErrCorrupt):
			bad = append(bad, BadFile{File: checkpoint.Name(g), Reason: err.Error()})
		default:
			return nil, false, err
		}
	}
	return bad, true, nil
}

// oldestLog returns the generation of the oldest log of r whose header passes for
// database db, or 0 when none does, the sequence of its first entry, and a line for
// each older log.
func (r *Recovery) oldestLog(db uint64) (uint64, uint64, []BadFile, error) {
	var bad []BadFile
	b := make([]byte, log.FramesStart)
	for _, g := range r.logs {
		clear(b)
		if err := r.reread(g, b, 0); err != nil {
			return 0, 0, nil, err
		}
		if h, _, ok := r.header(b, db, g); ok {
			return g, h.Sequence, bad, nil
		}
		bad = append(bad, BadFile{File: log.Name(g), Reason: headerReason})
	}
	return 0, 0, nil, nil
}

// partSegment is a segment of a part, with its key and the switch of its part.
type partSegment struct {
	key   channel.Key
	seg   state.Segment
	since uint64
}

// partLimit returns one above the identity in the name of each part file of the root of
// r. A crash in an earlier repair can leave a part that no head names.
func (r *Recovery) partLimit() (uint64, error) {
	infos, err := r.FS.List("")
	if err != nil {
		return 0, err
	}
	var limit uint64
	for _, info := range infos {
		if id, ok := names.ParseNumber(info.Name(), ".part"); ok {
			limit = max(limit, id+1)
		}
	}
	return limit, nil
}

// loadParts reads each part file of the root of r that passes its checks and that
// database db wrote. It returns their segments by identity, limits above every value in
// them, and a line for each part that it does not load. A segment in two parts takes
// the record of the newer switch.
func (r *Recovery) loadParts(
	db uint64,
) (map[uint64]partSegment, state.Limits, []BadFile, error) {
	infos, err := r.FS.List("")
	if err != nil {
		return nil, state.Limits{}, nil, err
	}
	var (
		bad    []BadFile
		limits state.Limits
		segs   = make(map[uint64]partSegment)
	)
	for _, info := range infos {
		id, ok := names.ParseNumber(info.Name(), ".part")
		if !ok || info.IsDir() {
			continue
		}
		p, err := checkpoint.ReadPart(r.FS, id)
		if errors.Is(err, place.ErrCorrupt) {
			bad = append(bad, BadFile{File: info.Name(), Reason: err.Error()})
			continue
		}
		if err != nil {
			return nil, state.Limits{}, nil, err
		}
		if p.DB != db {
			bad = append(bad, BadFile{
				File:   info.Name(),
				Reason: fmt.Sprintf("database %d wrote it, not database %d", p.DB, db),
			})
			continue
		}
		for _, ch := range p.Channels() {
			for seg := range ch.All() {
				if prev, ok := segs[seg.ID]; ok && prev.since >= p.Switch {
					continue
				}
				segs[seg.ID] = partSegment{key: ch.Key, seg: *seg, since: p.Switch}
			}
		}
	}
	for id, p := range segs {
		limits.Segments = max(limits.Segments, id+1)
		for _, ptr := range p.seg.Pointers.All() {
			limits.Alignments = max(
				limits.Alignments,
				uint64(ptr.Alignment.DomainIndex())+1,
			)
		}
	}
	return segs, limits, bad, nil
}

// adopt puts the segments of each part whose switch is at or before generation into the
// state, in order of switch. A part holds its segments as its switch left them, so a
// record of an older log must not act on them: it can delete samples that were written
// again after it.
func (rp *repairer) adopt(generation uint64) error {
	h := rp.r.headless
	if h == nil || generation <= h.loaded {
		return nil
	}
	var next []partSegment
	for _, p := range h.segments {
		if h.loaded < p.since && p.since <= generation {
			next = append(next, p)
		}
	}
	h.loaded = generation
	if len(next) == 0 {
		return nil
	}
	slices.SortFunc(next, func(a, b partSegment) int {
		return cmp.Or(cmp.Compare(a.since, b.since), cmp.Compare(a.seg.ID, b.seg.ID))
	})
	s := rp.state.ReplaySnapshot()
	byKey := make(map[channel.Key][]state.Segment)
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			byKey[ch.Key] = append(byKey[ch.Key], *seg)
		}
	}
	for _, p := range next {
		older, err := rp.giveWay(p.key, byKey[p.key], p.seg)
		if err != nil {
			return err
		}
		byKey[p.key] = append(older, p.seg)
	}
	s.Channels = nil
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		segs := byKey[key]
		slices.SortFunc(segs, func(a, b state.Segment) int {
			return cmp.Compare(a.ID, b.ID)
		})
		s.Channels = append(s.Channels, state.NewChannel(key, segs...))
	}
	return rp.open(s)
}

// giveWay returns segs, segments of key, without each one that shares a stamp with
// newer, a segment of the part of a later switch. A part holds only what was live at
// its switch, so the older segment left the state before it, and the record of that is
// lost. When its file is gone, giveWay lists it as removed. When it holds each sample
// of newer at the same alignment, newer is a rewrite of it, or was written again over a
// part of it: giveWay lists it as unrecovered unless newer holds all of its samples.
// Else a delete is lost, and giveWay returns an error that wraps place.ErrCorrupt,
// since it cannot tell which of the other samples that delete left.
func (rp *repairer) giveWay(
	key channel.Key,
	segs []state.Segment,
	newer state.Segment,
) ([]state.Segment, error) {
	var out []state.Segment
	for _, old := range segs {
		tr, ok := sharedRange(old, newer)
		if !ok {
			out = append(out, old)
			continue
		}
		_, err := rp.statSegment(key, old.ID, old.File)
		switch {
		case errors.Is(err, os.ErrNotExist):
			rp.listGone(held{key: key, seg: old})
		case err != nil:
			return nil, err
		case !covered(newer, old):
			return nil, errors.Wrapf(
				place.ErrCorrupt,
				"%s and %s both hold samples of key %d from %v to %v, and the record "+
					"that deleted the older ones is lost",
				names.Data(key, old.ID, old.File),
				names.Data(key, newer.ID, newer.File),
				key,
				tr.Start,
				tr.End,
			)
		case !covered(old, newer):
			if err = rp.setAside(
				key,
				old,
				names.Data(
					key,
					newer.ID,
					newer.File,
				)+" holds only some of its samples",
			); err != nil {
				return nil, err
			}
		}
		rp.dead[old.ID] = key
	}
	return out, nil
}

// sharedRange returns the first time range that a pointer of a and a pointer of b
// share, and false when they share no stamp.
func sharedRange(a, b state.Segment) (telem.TimeRange, bool) {
	for _, p := range a.Pointers.All() {
		for _, q := range b.Pointers.All() {
			tr := telem.TimeRange{
				Start: max(p.First, q.First),
				End:   min(p.Last, q.Last) + 1,
			}
			if tr.Start < tr.End {
				return tr, true
			}
		}
	}
	return telem.TimeRange{}, false
}

// covered reports whether b holds every sample of a at the same alignment.
func covered(a, b state.Segment) bool {
	for _, p := range a.Pointers.All() {
		end := p.Alignment.AddSamples(p.Samples)
		for at := p.Alignment; at < end; {
			found := false
			for _, q := range b.Pointers.All() {
				if q.Holds(at) {
					at, found = q.Alignment.AddSamples(q.Samples), true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

// revive lists, by key, the segments of the state whose part is older than the oldest
// log.
func (rp *repairer) revive() {
	h := rp.r.headless
	if h == nil {
		return
	}
	for _, ch := range rp.state.ReplaySnapshot().Channels {
		rev := Revived{Key: ch.Key, TimeRange: telem.TimeRange{
			Start: telem.TimeStampMax,
			End:   telem.TimeStampMin,
		}}
		for seg := range ch.All() {
			p, ok := h.segments[seg.ID]
			if !ok || p.since >= rp.r.Head.Generation {
				continue
			}
			rev.Segments++
			for _, ptr := range seg.Pointers.All() {
				rev.TimeRange.Start = min(rev.TimeRange.Start, ptr.First)
				rev.TimeRange.End = max(rev.TimeRange.End, ptr.Last+1)
			}
		}
		if rev.Segments > 0 {
			rp.rep.Revived = append(rp.rep.Revived, rev)
		}
	}
}

// gap is a gap of the walk: the generation of the log that it is in or after, and the
// sequence of the last entry that it lost.
type gap struct{ generation, last uint64 }

// lostLog is a lost log of a walk, or a run of missing logs from generation to last,
// and why it counts as lost.
type lostLog struct {
	generation, last uint64
	reason           string
}

// start is where a walk goes on: the bytes of a log, the offset of a frame in them, the
// sequence of the first entry of the frame, and the crc that the frame links to.
type start struct {
	b        []byte
	at       int64
	sequence uint64
	prev     uint32
}

// firstLog returns the start of the walk: the log of the head, or what passLost returns
// when that log is lost. It returns false when no log holds an entry after the head.
func (r *Recovery) firstLog() (start, bool, error) {
	b, _, prev, ok, err := r.headLog()
	if err == nil {
		return start{b, log.FramesStart, r.First, prev}, ok, nil
	}
	if !errors.Is(err, place.ErrCorrupt) {
		return start{}, false, err
	}
	r.Gen, r.Pos = r.Head.Generation-1, log.Position{Sequence: r.covered + 1}
	return r.passLost(r.Pos.Sequence, err)
}

// passLost moves r past the lost logs after its log, to the next log that can be read,
// and returns the start of the walk there. A log is lost when it was live, and is
// missing or holds no header that passes. A lost log that still holds a valid frame can
// be read from that frame on. sequence is the entry after the last valid frame of r,
// and passLost adds a gap when that entry is lost. It returns false at the end of the
// logs, and stop, the error of recovery there, when no log is lost. It refuses a root
// that holds a file of generation math.MaxUint64, which leaves no generation for the
// repair to write, with an error that wraps place.ErrCorrupt and names the file.
func (r *Recovery) passLost(sequence uint64, stop error) (start, bool, error) {
	first, live := r.Gen+1, r.newestLive()
	last := max(live, newest(r.logs))
	if err := r.checkRoom(last); err != nil {
		return start{}, false, err
	}
	for g := first; g <= last; g++ {
		if end, missing := r.passMissing(g, last); missing {
			g = end
			continue
		}
		b, exists, err := r.readInto(&r.Following, g)
		if err != nil {
			return start{}, false, err
		}
		h, crc, passes, err := r.verifiedHeader(b, r.DB, g)
		if err != nil {
			return start{}, false, err
		}
		if passes && g == first {
			return start{}, false, stop
		}
		s, ok, unused := start{b, log.FramesStart, h.Sequence, crc}, true, false
		if passes {
			err = checkSize(h, b)
		} else {
			spare := g == last && g > live
			s, ok, unused, err = r.lostStart(b, g, sequence, exists, spare)
		}
		if err != nil {
			return start{}, false, err
		}
		if unused {
			break
		}
		if !ok {
			continue
		}
		if s.sequence < sequence {
			return start{}, false, errors.Wrapf(
				place.ErrCorrupt,
				"log %d starts at entry %d, before the end of the logs before it at "+
					"entry %d",
				g,
				s.sequence,
				sequence,
			)
		}
		if s.sequence > sequence {
			r.gaps = append(r.gaps, gap{first, s.sequence - 1})
		}
		r.Gen, r.First, r.logHeader, r.Size = g, s.sequence, h, int64(len(b))
		r.Buf, r.Following = r.Following, r.Buf
		return s, true, nil
	}
	if len(r.lost) == 0 || r.lost[len(r.lost)-1].generation < first {
		return start{}, false, stop
	}
	r.gaps = append(r.gaps, gap{first, sequence - 1})
	return start{}, false, nil
}

// checkRoom returns an error that wraps place.ErrCorrupt and names the file when last,
// the newest generation of the root, is math.MaxUint64: no generation can follow it.
func (r *Recovery) checkRoom(last uint64) error {
	if last < math.MaxUint64 {
		return nil
	}
	name := "a part"
	switch {
	case slices.Contains(r.logs, last):
		name = log.Name(last)
	case last == r.Head.Generation || slices.Contains(r.Heads, last):
		name = checkpoint.Name(last)
	}
	return errors.Wrapf(
		place.ErrCorrupt,
		"the root holds %s of generation %d, which leaves no generation for the "+
			"repair to write",
		name,
		last,
	)
}

// passMissing lists the run of missing logs from g, up to last, as one lost log, and
// returns the last generation of the run. It returns false when the log of g exists.
func (r *Recovery) passMissing(g, last uint64) (uint64, bool) {
	i, exists := slices.BinarySearch(r.logs, g)
	if exists {
		return 0, false
	}
	if i < len(r.logs) {
		last = min(last, r.logs[i]-1)
	}
	r.lost = append(r.lost, lostLog{g, last, missingReason(g, last)})
	return last, true
}

// lostStart lists g as lost and returns where a walk starts in b, its log, which holds
// no header that passes. ok is false when b holds no valid frame. When spare and b
// holds only zeros, it lists nothing and returns unused: no switch used the log, so the
// walk ends there. sequence is the entry after the logs before it.
func (r *Recovery) lostStart(
	b []byte,
	g, sequence uint64,
	exists, spare bool,
) (s start, ok, unused bool, err error) {
	s, at, err := r.headerless(b, g, sequence)
	if err != nil {
		return start{}, false, false, err
	}
	if at == 0 && spare {
		if unused, err = r.zeros(b, g, log.FramesStart); err != nil || unused {
			return start{}, false, unused, err
		}
	}
	r.lost = append(r.lost, lostLog{g, g, lostLogReason(exists, at)})
	return s, at != 0, false, nil
}

// headerless returns where a walk starts in b, the log of generation g with no header
// that passes, and the offset of its first valid frame, or 0 when it holds none.
// sequence is the entry after the logs before it, where a bad first frame starts.
func (r *Recovery) headerless(b []byte, g, sequence uint64) (start, int64, error) {
	at, f, ok, err := r.findFrame(b, g, log.FramesStart)
	if err != nil || !ok {
		return start{}, 0, err
	}
	s := start{b: b, at: log.FramesStart, sequence: sequence}
	if at == log.FramesStart {
		s.sequence, s.prev = f.Sequence, f.PrevCRC
	}
	return s, at, nil
}

// missingReason is the reason of a run of missing logs from g to last.
func missingReason(g, last uint64) string {
	if g == last {
		return lostLogReason(false, 0)
	}
	return "the log is missing, and so is each log after it up to " + log.Name(last)
}

// lostLogReason returns the reason of a lost log whose file exists or not, and whose
// first valid frame is at offset at, or 0 when it holds none.
func lostLogReason(exists bool, at int64) string {
	switch {
	case !exists:
		return "the log is missing"
	case at == 0:
		return headerReason
	}
	return fmt.Sprintf(
		"%s, so the repair read its entries from offset %d",
		headerReason,
		at,
	)
}

// newestLive returns the generation of the newest log that the head in use, another
// head, or a part of a switch shows to have been live.
func (r *Recovery) newestLive() uint64 {
	g := max(r.Head.Generation, newest(r.Heads))
	if r.headless != nil {
		for _, p := range r.headless.segments {
			g = max(g, p.since)
		}
	}
	return g
}

// frameAfter returns the first valid frame after the last one of the log of r in b,
// which ends at end. sequence and prev are what the next frame must hold. When b holds
// no frame, and the next log goes on from another one, the last frame of b is bad:
// frameAfter returns the end of b, and a frame with the sequence and link of that log.
func (r *Recovery) frameAfter(
	b []byte,
	end int64,
	sequence uint64,
	prev uint32,
) (int64, log.Frame, bool, error) {
	at, f, found, err := r.findFrame(b, r.Gen, end)
	if err != nil || found || !slices.Contains(r.logs, r.Gen+1) {
		return at, f, found, err
	}
	header := make([]byte, log.FramesStart)
	if err = r.reread(r.Gen+1, header, 0); err != nil {
		return 0, log.Frame{}, false, err
	}
	h, _, passes, err := r.verifiedHeader(header, r.DB, r.Gen+1)
	if err != nil || !passes || h.Sequence == sequence && h.PrevCRC == prev {
		return 0, log.Frame{}, false, err
	}
	return int64(len(b)), log.Frame{Sequence: h.Sequence, PrevCRC: h.PrevCRC}, true, nil
}

// with returns segs with each segment of the parts that the state does not hold yet.
func (h *headless) with(segs map[uint64]held) map[uint64]held {
	if h == nil {
		return segs
	}
	out := maps.Clone(segs)
	for id, p := range h.segments {
		if p.since > h.loaded {
			out[id] = held{key: p.key, seg: p.seg}
		}
	}
	return out
}

// later reports whether a part that the state does not hold yet holds a segment of key.
func (h *headless) later(key channel.Key) bool {
	return h != nil && h.newest[key] > h.loaded
}

// keep returns records, an entry of the log of generation, without what a part of a
// newer switch holds: each record of one of its segments, and each slot and cut of one
// in a Commit or a Tombstone.
func (h *headless) keep(generation uint64, records []log.Record) []log.Record {
	inPart := func(segment uint64) bool {
		p, ok := h.segments[segment]
		return ok && p.since > generation
	}
	out := make([]log.Record, 0, len(records))
	for _, rec := range records {
		switch r := rec.(type) {
		case *log.Create:
			if inPart(r.Segment) {
				continue
			}
		case *log.Seal:
			if inPart(r.Segment) {
				continue
			}
		case *log.Check:
			if inPart(r.Segment) {
				continue
			}
		case *log.Replace:
			if inPart(r.Old) || inPart(r.New) {
				continue
			}
		case *log.Commit:
			c := *r
			c.Slots = slices.DeleteFunc(slices.Clone(r.Slots), func(s log.Slot) bool {
				return inPart(s.Segment)
			})
			if len(c.Slots) == 0 {
				continue
			}
			rec = &c
		case *log.Tombstone:
			t := *r
			if t.Left != nil && inPart(t.Left.Segment) {
				t.Left = nil
			}
			if t.Right != nil && inPart(t.Right.Segment) {
				t.Right = nil
			}
			rec = &t
		}
		out = append(out, rec)
	}
	return out
}

// KillsIn returns the kills lookup of Scan and Salvage for the part p: the kills of
// the channel of chs at the position of a key in keys, and false for a key whose
// channel cannot hold a live record of p.
func KillsIn(
	p state.Part,
	keys []channel.Key,
	chs []*state.Channel,
) func(key channel.Key) ([]state.Kill, bool) {
	return func(key channel.Key) ([]state.Kill, bool) {
		i, ok := slices.BinarySearch(keys, key)
		if !ok || !MayHold(p, chs[i]) {
			return nil, false
		}
		return chs[i].Kills, true
	}
}

// MayHold reports whether p can hold a live record of the key of ch.
func MayHold(p state.Part, ch *state.Channel) bool {
	return ch != nil && ch.Oldest != 0 && ch.Oldest <= p.ID && p.ID <= ch.Newest
}
