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
	"context"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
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

// repairer holds the state of one repair: the recovery of the root, the state that it
// rebuilds in replay mode, and the report.
type repairer struct {
	cfg *RootConfig
	fs  xfs.FS
	r   *Recovery
	// state is in replay mode for the whole repair, and holds the records of the parts.
	state *state.State
	// ckpt reads the parts of the head of recovery and writes the head of the repair,
	// whose failure it leaves in failed.
	ckpt   *checkpoint.Owner
	failed error
	// dead holds the key of each segment that the state left: the buried segments of
	// the head and each segment that a record buried.
	dead map[uint64]channel.Key
	// gap holds what the entries from the bad frame under repair to the next one name,
	// after what every entry after the bad frame under repair names, and all what every
	// entry after the first bad frame names.
	gap, after, all *later
	// since holds what every entry after the head names, when the head has a bad part.
	since *later
	// next is the generation that the repair writes: one above every head, every log
	// that the walk read, and every lost log. It can name a log that a switch prepared
	// and never used: a higher one would make that log look lost after a crash. That
	// log holds no valid frame: the walk reads each later log whose header passes, and
	// lists as lost each other log with a byte other than zero after its headers.
	next uint64
	// lastLost holds, by clock, the last stamp that it can have lost in an earlier gap,
	// in a skipped Commit, or with a segment whose file is gone.
	lastLost map[channel.Key]telem.TimeStamp
	// copies holds, for each copy that copyOf checked, by its segment, the reason that
	// its file fails the checks of the Replace that made it, or nil.
	copies map[uint64]error
	// A search for a cut can probe one checked segment many times.
	checked segment.Committed
	// files holds the key of each segment file whose segment the state never held and
	// no later Create makes.
	files map[uint64]channel.Key
	// fresh is the least alignment number that the repair gave a rebuilt pointer.
	fresh uint64
	// aside holds the unrecovered segments whose files an earlier repair set aside,
	// such as one that a crash stopped before its commit point.
	aside set.Set[uint64]
	// lost is true for a root that holds segment or part files and no head or log of
	// its database. The repair makes a new database and sets aside each segment file
	// and each part file.
	lost bool
	rep  Report
}

// RepairRoot repairs the root of cfg, as cesium.Repair does. It writes nothing before
// confirm returns true for the report.
func RepairRoot(
	ctx context.Context,
	cfg *RootConfig,
	confirm func(Report) bool,
) (Report, error) {
	rp, err := openRepair(cfg)
	if err != nil || rp == nil {
		return Report{}, err
	}
	if rp.lost {
		if !confirm(rp.rep) {
			return rp.rep, nil
		}
		if err = rp.writeLost(ctx); err != nil {
			return Report{}, err
		}
		return rp.rep, nil
	}
	if err = rp.find(ctx); err != nil {
		return Report{}, err
	}
	if !rp.rep.needed() {
		return rp.rep, nil
	}
	if err = rp.repairGaps(ctx); err != nil {
		return Report{}, err
	}
	rp.rep.sort()
	if !confirm(rp.rep) {
		return rp.rep, nil
	}
	if err = rp.write(ctx); err != nil {
		return Report{}, err
	}
	return rp.rep, nil
}

// openRepair reads the newest head of the root of cfg that passes, with no write, and
// returns the repairer of its state, or nil for an unused root. When no head passes, it
// rebuilds the state from the parts and the logs.
func openRepair(cfg *RootConfig) (*repairer, error) {
	r, old, err := Open(cfg)
	if err != nil {
		return nil, err
	}
	r.readOnly = true
	if old && len(r.Heads) == 0 {
		return nil, errors.Wrap(
			errors.ErrUnsupported,
			"the root holds the old layout, which an open converts",
		)
	}
	snapshot, err := r.PickHead()
	if errors.Is(err, ErrHeadsLost) {
		return openLost(cfg, r)
	}
	var bad []BadFile
	if errors.Is(err, place.ErrCorrupt) {
		if snapshot, bad, err = r.repairHead(err); err != nil {
			return nil, err
		}
	}
	if err != nil || snapshot == nil {
		return nil, err
	}
	r.covered = snapshot.Sequence
	rp := &repairer{
		cfg:      cfg,
		fs:       cfg.FS,
		r:        r,
		dead:     make(map[uint64]channel.Key),
		lastLost: make(map[channel.Key]telem.TimeStamp),
		copies:   make(map[uint64]error),
		files:    make(map[uint64]channel.Key),
		aside:    set.New[uint64](),
	}
	rp.rep.BadFiles = bad
	if err = rp.open(snapshot); err != nil {
		return nil, err
	}
	if r.headless != nil {
		return rp, nil
	}
	if err = rp.own(r.Parts); err != nil {
		return nil, err
	}
	if err = rp.putBack(snapshot, r.Parts.Parts()); err != nil {
		return nil, err
	}
	return rp, rp.unindex(snapshot)
}

// openLost returns the repairer of a root that holds segment or part files and no head
// or log of its database.
func openLost(cfg *RootConfig, r *Recovery) (*repairer, error) {
	rp := &repairer{cfg: cfg, fs: cfg.FS, r: r, aside: set.New[uint64](), lost: true}
	if err := rp.listLost(); err != nil {
		return nil, err
	}
	return rp, nil
}

// open sets the state of rp to that of snapshot, in replay mode, without the buried
// segments of snapshot, which it lists.
func (rp *repairer) open(snapshot *state.Snapshot) (err error) {
	buried := bury(snapshot)
	rp.rep.Buried = append(rp.rep.Buried, buried...)
	for _, s := range buried {
		rp.dead[s.Segment] = s.Key
	}
	cfg := StateConfig(rp.cfg)
	cfg.Append = func(*log.Entry) {}
	cfg.OnHead = func(uint64, *state.Snapshot) {}
	cfg.OnDead = func(dead []state.Dead) {
		for _, d := range dead {
			rp.dead[d.Segment] = d.Key
		}
	}
	if rp.r.Parts != nil {
		cfg.Generation, cfg.Parts = rp.r.Head.Generation, rp.r.Parts.Parts()
	}
	rp.state, err = state.Open(cfg, snapshot)
	return err
}

// unindex gives the repair an owner with no part when a part of snapshot does not
// read. The state holds the records of each part that reads, so the head of the repair
// names no part.
func (rp *repairer) unindex(snapshot *state.Snapshot) error {
	if len(rp.rep.BadParts) == 0 {
		return nil
	}
	h := checkpoint.Header{Generation: rp.r.Head.Generation}
	return rp.own(checkpoint.NewIndex(h, &state.Snapshot{Limits: snapshot.Limits}))
}

// own sets the checkpoint owner of rp to one whose last head names parts.
func (rp *repairer) own(parts *checkpoint.Index) error {
	var err error
	rp.ckpt, err = checkpoint.New(checkpoint.Config{
		FS:         rp.fs,
		DB:         rp.r.DB,
		LogSize:    rp.r.LogSize,
		OnPrepared: func(uint64, error) {},
		OnFailed: func(_ uint64, err error) {
			rp.failed = errors.Join(rp.failed, err)
		},
		Executor: rp.cfg.Executor,
		Parts:    parts,
		// The clean of the head would remove a bad log before a lost one. The next open
		// cleans the root.
		CleanDisabled: true,
	})
	return err
}

// putBack puts the live records of parts, the parts of the head that holds snapshot,
// back in the state of rp, since a repair reads and changes every segment of the root.
// It lists each part that does not read.
func (rp *repairer) putBack(snapshot *state.Snapshot, parts []state.Part) error {
	keys := make([]channel.Key, len(snapshot.Channels))
	for i, ch := range snapshot.Channels {
		keys[i] = ch.Key
	}
	chs := make([]*state.Channel, len(keys))
	rp.state.Load(keys, chs)
	records := make(map[channel.Key][]state.Segment)
	files := segmentFiles{rp: rp}
	for _, p := range parts {
		add := func(key channel.Key, record state.Segment) {
			record.Part = p.ID
			records[key] = append(records[key], record)
		}
		err := rp.ckpt.Cache().Scan(p, checkpoint.KillsIn(p, keys, chs), add)
		if bad, ok := errors.AsType[checkpoint.PartError](err); ok {
			name, aside, nameErr := rp.partFile(p.ID)
			if nameErr != nil {
				return nameErr
			}
			rp.rep.BadParts = append(rp.rep.BadParts, BadPart{
				ID:        bad.ID,
				TimeRange: bad.TimeRange,
				Reason:    bad.Err.Error(),
				Name:      aside,
			})
			var lost checkpoint.Lost
			lost, err = rp.ckpt.Cache().
				Salvage(p, name, checkpoint.KillsIn(p, keys, chs), files.keyOf, add)
			rp.listUnread(p, bad.TimeRange, lost, chs)
			err = errors.Join(err, files.err)
		}
		if err != nil {
			return err
		}
	}
	return rp.state.PutBack(records)
}

// partFile returns the file of the part id to read: its own file, or, when an earlier
// repair renamed it aside and stopped before its commit, that name, which it also
// returns as aside.
func (rp *repairer) partFile(id uint64) (name, aside string, err error) {
	name = checkpoint.PartName(id)
	exists, err := rp.fs.Exists(name)
	if err != nil || exists {
		return name, "", err
	}
	renamed := name + damagedSuffix
	if exists, err = rp.fs.Exists(renamed); err != nil || !exists {
		return name, "", err
	}
	return renamed, renamed, nil
}

// listUnread lists in rp each channel of chs with live records of the bad part p that
// lost counts. When a record with no known key is lost, each channel whose part range
// spans p is listed with no count, since some of those records can be its own.
func (rp *repairer) listUnread(
	p state.Part,
	tr telem.TimeRange,
	lost checkpoint.Lost,
	chs []*state.Channel,
) {
	for _, ch := range chs {
		n, counted := lost.Keys[ch.Key]
		unknown := lost.Unnamed && ch.MayHold(p.ID)
		if unknown {
			n = 0
		}
		if counted || unknown {
			rp.rep.Unread = append(rp.rep.Unread, Unread{
				Key: ch.Key, Part: p.ID, Segments: n, TimeRange: tr,
			})
		}
	}
}

// bury takes each sealed segment with no pointer out of s, which a head never holds and
// Open refuses, and returns them.
func bury(s *state.Snapshot) []RepairSegment {
	var out []RepairSegment
	chs := make([]*state.Channel, 0, len(s.Channels))
	for _, ch := range s.Channels {
		var keep []state.Segment
		for seg := range ch.All() {
			if seg.Sealed && seg.Pointers.Len() == 0 {
				out = append(
					out,
					RepairSegment{Key: ch.Key, Segment: seg.ID, file: seg.File},
				)
				continue
			}
			keep = append(keep, *seg)
		}
		switch {
		case len(keep) == ch.Len():
			chs = append(chs, ch)
		case len(keep) > 0 || ch.Oldest != 0:
			c := state.NewChannel(ch.Key, keep...)
			c.Oldest, c.Newest = ch.Oldest, ch.Newest
			c.PartedSize, c.PartedLast = ch.PartedSize, ch.PartedLast
			chs = append(chs, c)
		}
	}
	s.Channels = chs
	return out
}

// find reads the logs: it applies each entry before the first bad frame to the state
// with replay, and lists the bad frames and their records. With a bad part, the state
// lacks the records of that part, which an entry can name, so find applies each record
// alone, as after a bad frame, once it knows every later entry.
func (rp *repairer) find(ctx context.Context) error {
	rp.gap, rp.all, rp.since = newLater(), newLater(), newLater()
	strict := len(rp.rep.BadParts) == 0
	var err error
	rp.rep.BadFrames, rp.rep.Lost, err = rp.r.walk(
		ctx,
		func(gap int, sequence uint64, records []log.Record) error {
			if !strict {
				rp.since.add(records)
			}
			if gap == 0 {
				if !strict {
					return nil
				}
				return rp.replay(sequence, records)
			}
			if gap == 1 {
				rp.gap.add(records)
			}
			rp.all.add(records)
			return nil
		},
	)
	rp.after = rp.all
	if err != nil {
		return err
	}
	if !strict {
		if _, _, err = rp.r.walk(
			ctx,
			func(gap int, sequence uint64, records []log.Record) error {
				if gap == 0 {
					return rp.replayEach(sequence, records)
				}
				return nil
			},
		); err != nil {
			return err
		}
	}
	rp.rep.Unread = slices.DeleteFunc(rp.rep.Unread, func(u Unread) bool {
		return rp.since.kills(u.Key, u.TimeRange)
	})
	rp.next = max(rp.r.Gen, newest(rp.r.Heads)) + 1
	for _, l := range rp.r.lost {
		rp.next = max(rp.next, l.last+1)
		rp.rep.BadFiles = append(
			rp.rep.BadFiles,
			BadFile{File: log.Name(l.generation), Reason: l.reason},
		)
	}
	return nil
}

// replay applies the records of the entry of sequence, which no damage comes before, as
// an open does, but skips and lists each Seal that the state refuses, since a Seal adds
// no sample. It fails on any other refused record: without it, a later Commit can take
// the wrong bytes, or a channel does not read.
func (rp *repairer) replay(sequence uint64, records []log.Record) error {
	skipped, err := rp.state.ReplayEach(sequence, records)
	if err != nil {
		return err
	}
	for _, s := range skipped {
		rec := recordOf(sequence, s.Record)
		if _, ok := s.Record.(*log.Seal); !ok {
			return errors.Wrapf(
				s.Reason,
				"a repair cannot skip the %s of entry %d",
				rec.Kind,
				sequence,
			)
		}
		rec.Reason = s.Reason.Error()
		rp.rep.Skipped = append(rp.rep.Skipped, rec)
		rp.rep.Refused = true
	}
	return nil
}

// lostReason is the reason of each record of a bad frame.
const lostReason = "from a bad frame, so it may be wrong"

// walk reads the logs after the head as Replay does, sets r.gaps and r.lost, and
// returns each bad frame that a valid frame or a later log follows, and the records of
// the bad frames. At a bad frame, it goes on from the valid frame after it, and at a
// lost log, from what passLost returns. It hands each entry of a valid frame to apply
// with the number of gaps before it, and leaves r at the end of the last valid frame.
// When no head passes, the first gap is the start of the walk, since the heads held
// what the logs before it named, and an entry leaves out what a part of a newer switch
// holds.
func (r *Recovery) walk(
	ctx context.Context,
	apply func(gap int, sequence uint64, records []log.Record) error,
) (bad []BadFrame, lost []RepairRecord, err error) {
	r.gaps, r.lost = nil, nil
	if r.headless != nil {
		r.gaps = append(r.gaps, gap{r.Head.Generation, r.headless.first - 1})
	}
	s, ok, err := r.firstLog()
	if err != nil || !ok {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, s.v.close()) }()
	each := func(sequence uint64, records []log.Record) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.headless != nil {
			records = r.headless.keep(r.Gen, records)
		}
		return apply(len(r.gaps), sequence, records)
	}
	for {
		if err = ctx.Err(); err != nil {
			return nil, nil, err
		}
		end, sequence, prev, err := r.framesIn(s.v, s.at, s.sequence, s.prev, each)
		if err != nil {
			return nil, nil, err
		}
		at, f, found, err := r.frameAfter(s.v, end, sequence, prev)
		if err != nil {
			return nil, nil, err
		}
		if found {
			bf, records, err := r.badFrame(end, sequence, at, f)
			if err != nil {
				return nil, nil, err
			}
			bad, lost = append(bad, bf), append(lost, records...)
			r.gaps = append(r.gaps, gap{bf.Generation, bf.LastSequence})
			s.at, s.sequence, s.prev = at, f.Sequence, f.PrevCRC
			continue
		}
		walked := s.v
		next, crc, ok, err := r.openNext(end, sequence, prev)
		if ok {
			s = start{next, log.FramesStart, r.First, crc}
		} else {
			r.Pos = log.Position{End: end, Sequence: sequence, PrevCRC: prev}
			s, ok, err = r.passLost(sequence, err)
		}
		if err = errors.Join(err, walked.close()); err != nil || !ok {
			return bad, lost, err
		}
	}
}

// badFrame returns the bad frame at end of the log of r.Gen, which entry sequence
// starts and the valid frame f at at follows, and the records of it that decode. It
// returns an error that wraps place.ErrCorrupt when f comes before sequence.
func (r *Recovery) badFrame(
	end int64,
	sequence uint64,
	at int64,
	f log.Frame,
) (BadFrame, []RepairRecord, error) {
	if f.Sequence < sequence {
		return BadFrame{}, nil, errors.Wrapf(
			place.ErrCorrupt,
			"log %d holds a frame of entry %d at %d after entry %d",
			r.Gen,
			f.Sequence,
			at,
			sequence,
		)
	}
	bf := BadFrame{
		Generation:    r.Gen,
		Offset:        uint64(end),
		FirstSequence: sequence,
		LastSequence:  f.Sequence - 1,
	}
	records, err := r.lostOf(bf, end, at)
	return bf, records, err
}

// lostOf returns the records of bf, a bad frame from off to at of the log of r.Gen, as
// far as a second read of its bytes decodes. The frame starts at off or at the next
// block. It returns no record of an entry that does not decode: bf names it.
func (r *Recovery) lostOf(bf BadFrame, off, at int64) ([]RepairRecord, error) {
	b := make([]byte, at-off)
	if err := r.reread(r.Gen, b, off); err != nil {
		return nil, err
	}
	count, entries, ok := log.DecodeUnchecked(b)
	if block := log.NextBlock(off); !ok && block < at {
		count, entries, ok = log.DecodeUnchecked(b[block-off:])
	}
	if !ok {
		return nil, nil
	}
	return r.recordsOf(bf, count, entries), nil
}

// recordsOf returns the records of the count entries of bf, up to the first entry that
// does not decode.
func (r *Recovery) recordsOf(bf BadFrame, count uint32, entries []byte) []RepairRecord {
	var out []RepairRecord
	sequence := bf.FirstSequence
	for range count {
		records, n, err := decodeEntry(&r.dec, entries)
		if err != nil || sequence > bf.LastSequence {
			break
		}
		for _, rec := range records {
			out = append(out, recordOf(sequence, rec))
		}
		entries, sequence = entries[n:], sequence+1
	}
	return out
}

// decodeEntry decodes the entry at the start of b with dec, and returns its records and
// its length.
func decodeEntry(dec *log.Decoder, b []byte) ([]log.Record, int, error) {
	n, err := dec.Reset(b)
	if err != nil {
		return nil, 0, err
	}
	var records []log.Record
	for {
		rec, ok, err := dec.Next()
		if err != nil {
			return nil, 0, err
		}
		if !ok {
			return records, n, nil
		}
		records = append(records, log.Clone(rec))
	}
}

// recordOf returns the line of the report for rec, a record of the entry of sequence of
// a bad frame.
func recordOf(sequence uint64, rec log.Record) RepairRecord {
	out := RepairRecord{Sequence: sequence, Reason: lostReason}
	switch rec := rec.(type) {
	case *log.Reserve:
		out.Kind = "Reserve"
	case *log.Create:
		out.Kind, out.Key = "Create", rec.Key
	case *log.Commit:
		out.Kind = "Commit"
		out.TimeRange = telem.TimeRange{
			Start: telem.TimeStamp(rec.First),
			End:   telem.TimeStamp(rec.Last) + 1,
		}
	case *log.Seal:
		out.Kind = "Seal"
	case *log.Tombstone:
		out.Kind, out.Key = "Tombstone", rec.Key
		out.TimeRange = telem.TimeRange{
			Start: telem.TimeStamp(rec.Start),
			End:   telem.TimeStamp(rec.End),
		}
	case *log.Replace:
		out.Kind = "Replace"
	case *log.Kept:
		out.Kind = "Kept"
	case *log.Drop:
		out.Kind, out.Key = "Drop", rec.Key
	case *log.Restart:
		out.Kind = "Restart"
	case *log.Check:
		out.Kind, out.Key = "Check", rec.Key
	case *log.Intent:
		out.Kind, out.Key = "Intent", rec.Key
	}
	return out
}

// eachDir calls each with the key and the files of each channel directory, by rising
// key.
func (rp *repairer) eachDir(each func(key channel.Key, infos []xfs.FileInfo)) error {
	keys, err := names.ListDirs(rp.fs)
	if err != nil {
		return err
	}
	for _, key := range keys {
		infos, err := rp.fs.List(names.Dir(key))
		if err != nil {
			return err
		}
		each(key, infos)
	}
	return nil
}
