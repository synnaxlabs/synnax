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
	"context"
	"slices"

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

// Report is what a repair of the pointer log layout found in a root, and what it did.
// Each list is in rising order of key and segment, or of sequence, so the reports of
// two repairs of one root compare equal.
type Report struct {
	// BadFiles holds each lost log, with one line for a run of missing logs, and, when
	// no head of the root passes its checks, each other head, log, and part file that
	// the repair does not load, by name.
	BadFiles []BadFile
	// Revived holds, by key, the segments that the repair loads from the parts older
	// than its oldest log. Only a lost head held a delete between the two, so samples
	// that it deleted can be back.
	Revived []Revived
	// BadFrames holds each bad frame of the logs that a valid frame or a later log
	// follows, in log order. A root with none, no bad part, no bad file, and no buried
	// segment opens.
	BadFrames []BadFrame
	// BadParts holds each part of the head that does not read, or each part file of a
	// root whose heads and logs are lost, in order of identity. The repair writes the
	// records of the other parts to its head, or to new parts, so its head names no
	// part of the head before it. It renames the file of each bad part
	// <P>.part.damaged. It keeps each live record of a bad part that reads, and
	// Unrecovered lists the file of each segment whose record in a bad part does not.
	BadParts []BadPart
	// Unread holds each channel of a bad part with records that do not read, by part,
	// then key, unless a dead mark, a kill, a Drop of its key, or a delete of the whole
	// time range of the part after the head covers them. The channel can lack samples
	// in the time range of the part.
	Unread []Unread
	// Rebuilt holds each extent of the bad frames that the repair places. The
	// extents of one clock write share a fresh alignment, or the alignment of the
	// samples in the copy of a clock segment whose file is gone.
	Rebuilt []RepairExtent
	// Unplaced holds each extent that the repair does not place, with why: an extent
	// in a segment file, or the committed bytes that a file cut short lacks. The latter
	// has the samples and the time range of the pointers that reach past the end of the
	// file.
	Unplaced []RepairExtent
	// Tails holds the last block of each segment whose last commit was in a bad frame,
	// which nothing checks.
	Tails []RepairExtent
	// Unrecovered holds each segment file that the repair cannot place, which it
	// renames <S>.seg.unrecovered unless an earlier repair did.
	Unrecovered []RepairFile
	// Unnamed lists the old data files that no segment names after repair, by key
	// and file number. Their paths are relative to the root. Each file stays in place.
	Unnamed []string
	// Removed holds each segment whose file is gone, which leaves the state.
	Removed []RepairSegment
	// Untimed holds each extent of data that leaves the state because no segment of
	// its clock holds its stamps any more, as after a clock segment of Removed. Its
	// bytes stay in its file.
	Untimed []RepairExtent
	// Buried holds each sealed segment of the head with no pointer, which leaves the
	// state.
	Buried []RepairSegment
	// Lost holds the records of the bad frames, as far as they decode. A repair never
	// applies them.
	Lost []RepairRecord
	// Skipped holds each record of a valid frame after a bad frame that breaks a rule,
	// which the repair skips. Reason names the rule. A repair skips only the channels
	// of a Commit that break a rule, unless the rule covers the whole Commit. Unplaced
	// lists the samples that it skips.
	Skipped []RepairRecord
	// Repaired is true when the repair committed.
	Repaired bool
	// Generation is the generation of the log that a committed repair wrote, or 0.
	Generation uint64
}

// needed reports whether the root of r needs a repair to open.
func (r *Report) needed() bool {
	return len(r.BadFiles) > 0 || len(r.BadFrames) > 0 || len(r.BadParts) > 0 ||
		len(r.Buried) > 0
}

// BadFrame is a bad frame of a log, which a valid frame or a later log follows.
type BadFrame struct {
	// Generation is the generation of the log, and Offset the end of the valid frame
	// before the bad frame, where the bad bytes can start.
	Generation, Offset uint64
	// FirstSequence and LastSequence are the sequences of the entries that the frame
	// held: those between its neighbors.
	FirstSequence, LastSequence uint64
	// Name is the name that a committed repair gave the log, or empty.
	Name string
}

// BadPart is a part of the checkpoint that a repair cannot read.
type BadPart struct {
	// ID is the identity of the part, and TimeRange the time range of its samples.
	ID        uint64
	TimeRange telem.TimeRange
	// Reason says why the part does not read.
	Reason string
	// Name is the name that a repair gave the file of the part, or empty.
	Name string
}

// Unread is a channel of a bad part with live records that a repair does not read.
type Unread struct {
	Key ChannelKey
	// Part is the identity of the part.
	Part uint64
	// Segments is the number of records that do not read, or 0 when it is not known.
	Segments int
	// TimeRange is the time range of the samples of the part.
	TimeRange telem.TimeRange
}

// BadFile is a head, a log, or a part file that a repair does not load, or a log that
// is missing, with each missing log right after it.
type BadFile struct {
	// File is the name of the file in the root.
	File string
	// Reason says why the repair does not load it.
	Reason string
	// Name is the name that a committed repair gave the file, or empty, as for a file
	// that is missing.
	Name string
}

// CommittedError is the error of a repair that failed after its commit point. The
// database opens, and Report is what the repair wrote.
type CommittedError struct {
	// Report is the report of the committed repair.
	Report Report
	// Err names each damaged file that the repair did not set aside.
	Err error
}

// Error implements error.
func (e CommittedError) Error() string { return e.Err.Error() }

// Unwrap returns Err.
func (e CommittedError) Unwrap() error { return e.Err }

// Revived is what a repair loads of a key from the parts older than its oldest log.
type Revived struct {
	Key ChannelKey
	// Segments is the number of segments.
	Segments int
	// TimeRange holds every sample of the segments.
	TimeRange telem.TimeRange
}

// RepairExtent is an extent of samples of a segment that a repair lists.
type RepairExtent struct {
	Key     ChannelKey
	Segment uint64
	file    uint16
	// Bytes and Samples are the size of the extent, in stream bytes and in samples.
	Bytes   telem.Size
	Samples int64
	// TimeRange is the time range of the samples, or the zero range when it is not
	// known.
	TimeRange telem.TimeRange
	// Open is true for an extent that no later record ends, which can hold samples that
	// a writer wrote and never committed.
	Open bool
	// Reason says why the repair does not place the extent, or is empty.
	Reason string
}

// Filename returns the name of the segment file of r in the root before the repair.
func (r RepairExtent) Filename() string {
	return names.Data(r.Key, r.Segment, r.file)
}

// RepairFile is a segment file that a repair lists, or a version 0 segment in an old
// data file, which other segments share.
type RepairFile struct {
	// Key is the key of the directory of the file, and Segment the identity of the
	// segment.
	Key     ChannelKey
	Segment uint64
	file    uint16
	// Bytes is the size of the file, or the committed length of a version 0 segment.
	Bytes telem.Size
	// Reason says why the repair lists the file.
	Reason string
	// Name is the name of the file after a committed repair, or empty, as for an old
	// data file, which stays in place.
	Name string
}

// Filename returns the name of the file of f in the root before the repair.
func (f RepairFile) Filename() string {
	return names.Data(f.Key, f.Segment, f.file)
}

// RepairSegment is a segment that a repair lists.
type RepairSegment struct {
	Key     ChannelKey
	Segment uint64
	file    uint16
	// TimeRange is the time range of its samples, or the zero range when it holds none.
	TimeRange telem.TimeRange
}

// Filename returns the name of the file of s in the root before the repair.
func (s RepairSegment) Filename() string {
	return names.Data(s.Key, s.Segment, s.file)
}

// RepairRecord is a record of a log that a repair lists.
type RepairRecord struct {
	// Sequence is the sequence of the entry of the record.
	Sequence uint64
	// Kind names the record, such as Tombstone or Commit, or is empty when none
	// decodes.
	Kind string
	// Key is the key that the record names, or 0.
	Key ChannelKey
	// TimeRange is the time range that the record names, or the zero range.
	TimeRange telem.TimeRange
	// Reason says why the repair lists the record.
	Reason string
}

// lostReason is the reason of each record of a bad frame.
const lostReason = "from a bad frame, so it may be wrong"

// Repair finds the bad frames of the logs of the root dirname on the pointer log
// layout, the extents of those frames that it rebuilds from the segment files, the
// parts that do not read, and the bytes that it cannot place, and hands the report to
// confirm. opts are those of Open. When no head of the root passes its checks, Repair
// rebuilds the state from the parts and the logs, and lists each head and part that it
// does not load. A root with a bad frame, a bad part, a bad file, or a buried segment
// gets the report, also when it opens, and Repair writes only when confirm returns
// true: the unrecovered segment files renamed aside, a new log and head, whose header
// sector is the commit point, then the bad logs and bad files renamed aside. Any other
// root that opens gets no confirm and no write. When confirm returns false, or ctx ends
// before the first write, every file keeps its bytes and its name.
//
// A root that holds a part or a segment file and no head or log of its database gets
// a new database: Repair lists each segment file and each part file, and once confirm
// returns true, it renames each one aside, then writes head 1 with a new identity,
// which the store of WithIdentityStore gets first, as an Open that makes a database
// does.
//
// Repair keeps whole files only: it sets aside each file that ends with no sample in
// the database. The next open, a delete, or a compaction can remove the other bytes
// that Report.Unplaced and Report.Tails list. To keep them, copy the file that
// RepairExtent.Filename names before confirm returns true.
//
// Repair refuses a root of the old layout, which Open converts, with an error that
// wraps errors.ErrUnsupported. It returns the error of recovery for damage that it does
// not repair, such as a root with logs where no head and no log header passes. It
// returns a zero Report with each error. An error after the commit point is a
// CommittedError, which holds the report of the committed repair.
func Repair(
	ctx context.Context,
	dirname string,
	confirm func(Report) bool,
	opts ...Option,
) (Report, error) {
	o, err := newOptions(dirname, opts...)
	if err != nil {
		return Report{}, err
	}
	if err = openFS(o); err != nil {
		return Report{}, err
	}
	return repairRoot(ctx, &o.rootConfig, confirm)
}

// repairRoot does the work of Repair on the root of cfg.
func repairRoot(
	ctx context.Context,
	cfg *rootConfig,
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

// repairer holds the state of one repair: the recovery of the root, the state that it
// rebuilds in replay mode, and the report.
type repairer struct {
	cfg *rootConfig
	fs  xfs.FS
	r   *recovery
	// state is in replay mode for the whole repair, and holds the records of the parts.
	state *state.State
	// ckpt reads the parts of the head of recovery and writes the head of the repair,
	// whose failure it leaves in failed.
	ckpt   *checkpoint.Owner
	failed error
	// dead holds the key of each segment that the state left: the buried segments of
	// the head and each segment that a record buried.
	dead map[uint64]ChannelKey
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
	lastLost map[ChannelKey]telem.TimeStamp
	// copies holds, for each copy that copyOf checked, by its segment, the reason that
	// its file fails the checks of the Replace that made it, or nil.
	copies map[uint64]error
	// A search for a cut can probe one checked segment many times.
	checked segment.Committed
	// files holds the key of each segment file whose segment the state never held and
	// no later Create makes.
	files map[uint64]ChannelKey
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

// openRepair reads the newest head of the root of cfg that passes, with no write, and
// returns the repairer of its state, or nil for an unused root. When no head passes, it
// rebuilds the state from the parts and the logs.
func openRepair(cfg *rootConfig) (*repairer, error) {
	r := &recovery{
		fs:       cfg.fs,
		readOnly: true,
		logSize:  cfg.logFileSize,
		held:     cfg.identity,
	}
	old, err := r.list()
	if err != nil {
		return nil, err
	}
	if old && len(r.heads) == 0 {
		return nil, errors.Wrap(
			errors.ErrUnsupported,
			"the root holds the old layout, which an open converts",
		)
	}
	snapshot, err := r.pickHead()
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
		fs:       cfg.fs,
		r:        r,
		dead:     make(map[uint64]ChannelKey),
		lastLost: make(map[ChannelKey]telem.TimeStamp),
		copies:   make(map[uint64]error),
		files:    make(map[uint64]ChannelKey),
		aside:    set.New[uint64](),
	}
	rp.rep.BadFiles = bad
	if err = rp.open(snapshot); err != nil {
		return nil, err
	}
	if r.headless != nil {
		return rp, nil
	}
	if err = rp.own(r.parts); err != nil {
		return nil, err
	}
	if err = rp.putBack(snapshot, r.parts.Parts()); err != nil {
		return nil, err
	}
	return rp, rp.unindex(snapshot)
}

// open sets the state of rp to that of snapshot, in replay mode, without the buried
// segments of snapshot, which it lists.
func (rp *repairer) open(snapshot *state.Snapshot) (err error) {
	buried := bury(snapshot)
	rp.rep.Buried = append(rp.rep.Buried, buried...)
	for _, s := range buried {
		rp.dead[s.Segment] = s.Key
	}
	cfg := stateConfig(rp.cfg)
	cfg.Append = func(*log.Entry) {}
	cfg.OnHead = func(uint64, *state.Snapshot) {}
	cfg.OnDead = func(dead []state.Dead) {
		for _, d := range dead {
			rp.dead[d.Segment] = d.Key
		}
	}
	if rp.r.parts != nil {
		cfg.Generation, cfg.Parts = rp.r.head.Generation, rp.r.parts.Parts()
	}
	rp.state, err = state.Open(cfg, snapshot)
	return err
}

// openLost returns the repairer of a root that holds segment or part files and no head
// or log of its database.
func openLost(cfg *rootConfig, r *recovery) (*repairer, error) {
	rp := &repairer{cfg: cfg, fs: cfg.fs, r: r, aside: set.New[uint64](), lost: true}
	if err := rp.listLost(); err != nil {
		return nil, err
	}
	return rp, nil
}

// unindex gives the repair an owner with no part when a part of snapshot does not
// read. The state holds the records of each part that reads, so the head of the repair
// names no part.
func (rp *repairer) unindex(snapshot *state.Snapshot) error {
	if len(rp.rep.BadParts) == 0 {
		return nil
	}
	h := checkpoint.Header{Generation: rp.r.head.Generation}
	return rp.own(checkpoint.NewIndex(h, &state.Snapshot{Limits: snapshot.Limits}))
}

// own sets the checkpoint owner of rp to one whose last head names parts.
func (rp *repairer) own(parts *checkpoint.Index) error {
	var err error
	rp.ckpt, err = checkpoint.New(checkpoint.Config{
		FS:         rp.fs,
		DB:         rp.r.db,
		LogSize:    rp.r.logSize,
		OnPrepared: func(uint64, error) {},
		OnFailed: func(_ uint64, err error) {
			rp.failed = errors.Join(rp.failed, err)
		},
		Executor: rp.cfg.executor,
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
	keys := make([]ChannelKey, len(snapshot.Channels))
	for i, ch := range snapshot.Channels {
		keys[i] = ch.Key
	}
	chs := make([]*state.Channel, len(keys))
	rp.state.Load(keys, chs)
	records := make(map[ChannelKey][]state.Segment)
	files := segmentFiles{rp: rp}
	for _, p := range parts {
		add := func(key ChannelKey, record state.Segment) {
			record.Part = p.ID
			records[key] = append(records[key], record)
		}
		err := scanPart(rp.ckpt.Cache(), p, keys, chs, add)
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
				Salvage(p, name, killsIn(p, keys, chs), files.keyOf, add)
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
		unknown := lost.Unnamed && mayHold(p, ch)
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

// find reads the logs: it applies each entry before the first bad frame to the state,
// and lists the bad frames and their records. With a bad part, the state lacks the
// records of that part, which an entry can name, so find applies each record alone,
// as after a bad frame, once it knows every later entry.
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
				return rp.state.Replay(sequence, records)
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
	rp.next = max(rp.r.gen, newest(rp.r.heads)) + 1
	for _, l := range rp.r.lost {
		rp.next = max(rp.next, l.last+1)
		rp.rep.BadFiles = append(
			rp.rep.BadFiles,
			BadFile{File: log.Name(l.generation), Reason: l.reason},
		)
	}
	return nil
}

// sort sorts each list of r.
func (r *Report) sort() {
	for _, list := range [][]RepairExtent{r.Rebuilt, r.Unplaced, r.Tails, r.Untimed} {
		slices.SortStableFunc(list, func(a, b RepairExtent) int {
			return cmp.Or(
				cmp.Compare(a.Key, b.Key),
				cmp.Compare(a.Segment, b.Segment),
				cmp.Compare(a.TimeRange.Start, b.TimeRange.Start),
			)
		})
	}
	slices.SortFunc(r.Unrecovered, func(a, b RepairFile) int {
		return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Segment, b.Segment))
	})
	for _, list := range [][]RepairSegment{r.Removed, r.Buried} {
		slices.SortFunc(list, func(a, b RepairSegment) int {
			return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Segment, b.Segment))
		})
	}
	slices.SortFunc(r.BadFiles, func(a, b BadFile) int {
		return cmp.Compare(a.File, b.File)
	})
	slices.SortStableFunc(r.Skipped, func(a, b RepairRecord) int {
		return cmp.Compare(a.Sequence, b.Sequence)
	})
}

// walk reads the logs after the head as replay does, sets r.gaps and r.lost, and
// returns each bad frame that a valid frame or a later log follows, and the records of
// the bad frames. At a bad frame, it goes on from the valid frame after it, and at a
// lost log, from what passLost returns. It hands each entry of a valid frame to apply
// with the number of gaps before it, and leaves r at the end of the last valid frame.
// When no head passes, the first gap is the start of the walk, since the heads held
// what the logs before it named, and an entry leaves out what a part of a newer switch
// holds.
func (r *recovery) walk(
	ctx context.Context,
	apply func(gap int, sequence uint64, records []log.Record) error,
) ([]BadFrame, []RepairRecord, error) {
	r.gaps, r.lost = nil, nil
	if r.headless != nil {
		r.gaps = append(r.gaps, gap{r.head.Generation, r.headless.first - 1})
	}
	s, ok, err := r.firstLog()
	if err != nil || !ok {
		return nil, nil, err
	}
	var (
		bad  []BadFrame
		lost []RepairRecord
	)
	each := func(sequence uint64, records []log.Record) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.headless != nil {
			records = r.headless.keep(r.gen, records)
		}
		return apply(len(r.gaps), sequence, records)
	}
	for {
		end, sequence, prev, err := r.frames(s.b, s.at, s.sequence, s.prev, each)
		if err != nil {
			return nil, nil, err
		}
		at, f, found, err := r.frameAfter(s.b, end, sequence, prev)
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
		next, crc, ok, err := r.follow(end, sequence, prev)
		if ok {
			r.buf, r.following = r.following, r.buf
			s = start{next, log.FramesStart, r.first, crc}
			continue
		}
		r.pos = log.Position{End: end, Sequence: sequence, PrevCRC: prev}
		if s, ok, err = r.passLost(sequence, err); err != nil || !ok {
			return bad, lost, err
		}
	}
}

// badFrame returns the bad frame at end of the log of r.gen, which entry sequence
// starts and the valid frame f at at follows, and the records of it that decode. It
// returns an error that wraps place.ErrCorrupt when f comes before sequence.
func (r *recovery) badFrame(
	end int64,
	sequence uint64,
	at int64,
	f log.Frame,
) (BadFrame, []RepairRecord, error) {
	if f.Sequence < sequence {
		return BadFrame{}, nil, errors.Wrapf(
			place.ErrCorrupt,
			"log %d holds a frame of entry %d at %d after entry %d",
			r.gen,
			f.Sequence,
			at,
			sequence,
		)
	}
	bf := BadFrame{
		Generation:    r.gen,
		Offset:        uint64(end),
		FirstSequence: sequence,
		LastSequence:  f.Sequence - 1,
	}
	records, err := r.lostOf(bf, end, at)
	return bf, records, err
}

// lostOf returns the records of bf, a bad frame from off to at of the log of r.gen, as
// far as a second read of its bytes decodes. The frame starts at off or at the next
// block. It returns no record of an entry that does not decode: bf names it.
func (r *recovery) lostOf(bf BadFrame, off, at int64) ([]RepairRecord, error) {
	b := make([]byte, at-off)
	if err := r.reread(r.gen, b, off); err != nil {
		return nil, err
	}
	count, entries, ok := log.DecodeUnchecked(b)
	if block := (off + log.BlockSize - 1) &^ (log.BlockSize - 1); !ok && block < at {
		count, entries, ok = log.DecodeUnchecked(b[block-off:])
	}
	var out []RepairRecord
	sequence := bf.FirstSequence
	if ok {
		for range count {
			records, n, ok := decodeEntry(&r.dec, entries)
			if !ok || sequence > bf.LastSequence {
				break
			}
			for _, rec := range records {
				out = append(out, recordOf(sequence, rec))
			}
			entries, sequence = entries[n:], sequence+1
		}
	}
	return out, nil
}

// decodeEntry decodes the entry at the start of b with dec, and returns its records and
// its length, or false when it does not decode.
func decodeEntry(dec *log.Decoder, b []byte) ([]log.Record, int, bool) {
	n, err := dec.Reset(b)
	if err != nil {
		return nil, 0, false
	}
	var records []log.Record
	for {
		rec, ok, err := dec.Next()
		if err != nil {
			return nil, 0, false
		}
		if !ok {
			return records, n, true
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
