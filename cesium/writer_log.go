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
	"iter"
	"math"
	"slices"
	"strconv"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// logWriter writes one clock and the channels it times to the segments of the pointer
// log layout, or only channels of a clock whose stamps another writer stored. Write
// appends with no sync, Commit makes the written samples visible, and Sync makes the
// commits durable with one or more log entries.
type logWriter struct {
	e  *engine
	st *state.Writer
	// history reports the time range of a commit before the newest data of a key, and
	// of the samples that a take back takes out of view.
	history func(context.Context, HistoryChange)
	// clock is the key of the clock, and keys holds the clock first when the writer
	// writes it.
	clock ChannelKey
	keys  []*logKey
	byKey map[ChannelKey]*logKey
	// closed is true once a Close of the Writer closed w.
	closed bool
	// unstored is true for a writer that stamps and commits no bytes.
	unstored bool
	// streamed is true when Write returns the stamps of the samples that the writer
	// places on the stored stamps of its clock.
	streamed bool
	// skipsLate is WriterConfig.SkipsLate.
	skipsLate bool
	// room is the stamp of the first stored sample after the stretch of a writer with
	// skipsLate, or telem.TimeStampMin when the next write must read it again.
	room telem.TimeStamp
	// unclaimed counts the keys of w that another writer claims.
	unclaimed int
	// skip is the predicate of the running Write, which skipHeldKeys calls.
	skip func(ChannelKey) bool
	// in is the part of the frame of the running Write that w checked.
	in logFrame
	// skipHeldKeys is heldOrSkipped, bound at open so that a Write allocates nothing
	// for it.
	skipHeldKeys func(ChannelKey) bool
	// stamps places the samples of a writer that does not write its clock, and is nil
	// for a writer that does. failed is the error of the first Commit after the placer
	// stopped with an error, which every later Commit and Close return.
	stamps *placer
	failed error
	// early holds the bytes of the writes of a stored writer that came before its first
	// sample had a place, until the clock stamps start. lost holds an ErrSamplesDropped
	// for each key whose samples a commit asked to store and w dropped, which Close
	// returns.
	early     []earlyWrite
	earlySize int64
	lost      []error
	// plan is the placement of the checked frame of a writer with a source.
	plan timeOfPlan
	// adapt is the state of an adaptive group, and nil for every other group.
	adapt *adaptive
	// clockKey is the key of the clock while w does not write it. It joins keys at the
	// first write that holds a series of the clock.
	clockKey *logKey
	// against counts the oldest Commits of logged that w committed against the stored
	// stamps of its clock before it took the clock. The next sync waits for their
	// stamps.
	against int
	// pinned is true from the switch to the clock until the first sync that succeeds,
	// which releases the pin of the clock.
	pinned bool
	// wanted holds the keys of the running Write that w does not claim and that its
	// skip does not skip.
	wanted []ChannelKey
	// syncClock is the SyncClock of the writer's group.
	syncClock func(context.Context) error
	// takeBacks counts the take backs of w, and takeBackErr is the error of the last
	// one. A take back takes every commit that no sync made durable, so a sync or a
	// move that sees the count change while it waits returns that error.
	takeBacks   uint64
	takeBackErr error
	// lock is the lock of the Writer that holds w. The caller of each method holds it,
	// and a wait for stamps releases it.
	lock *writerLock
	// extra holds the keys of the clock that a Handoff moved to w and that w does not
	// write. w holds their claims and open segments until they move on or w closes.
	extra []*logKey
	// whole and cuts hold the series of the frame in writeData and the byte offset that
	// each has written, or -1 for a series that it skips.
	whole []telem.Series
	cuts  []int
	// read holds the stamps that stampBatch read, one for each range of samples.
	read []keyRange
	// tail holds the uncommitted bytes that carry moves to a new segment.
	tail []byte
	// waited is true once the writer waited for the orphan pass, which it does before
	// its first segment file write.
	waited bool
	// number is the alignment number of the stretch, or zero before its first write,
	// and next the index of the next sample in it.
	number, next uint32
	// last is the last stamp of the clock that w wrote or that the clock kept. step is
	// the smallest time between two stamps that follow each other in the stretch, or
	// zero when that is unknown. known is true when the time from last to the next
	// stamp may become the step.
	last  telem.TimeStamp
	step  telem.TimeSpan
	known bool
	// idle is true until the first write of a writer with no start, which starts its
	// claims.
	idle bool
	// fresh is true until the first stretch of the session, which may go on with the
	// stretch that the clock kept.
	fresh bool
	// The uncommitted range: the index of its first sample, its first and last stamps,
	// and its sample count.
	from       uint32
	first, end telem.TimeStamp
	samples    uint32
	// lastCommit is the end of the last commit, or the start of the writer.
	lastCommit telem.TimeStamp
	// landed is true when the running write put samples in a key of w. writeSkipped is
	// true when a write skipped a key of w, landed in none, and no later write landed
	// in w. The next Commit then commits nothing in w.
	landed, writeSkipped bool
	// start is the start of the writer, or its first stamp for a writer with no start.
	// The commits of w lie from start to lastCommit.
	start telem.TimeStamp
	// since is the end of the last commit of the stretch, or zero before its first.
	since    telem.TimeStamp
	frames   int
	entry    log.Entry
	excluded []ChannelKey
	sealed   []keyedHandle
	// batch holds the keys of the commit in progress, withheld the keys with samples
	// that skip keeps out of it, records its records, and commits the copies of the
	// records that the state commits and the entry logs.
	batch    []*logKey
	withheld []ChannelKey
	records  []logRecord
	commits  []*log.Commit
	// queued holds the full entries before entry, oldest first, which the next sync
	// logs in order, so no entry passes the entry limit.
	queued []log.Entry
	// logged holds the Commits of queued and entry. spent holds those of the entries
	// since the last state commit that succeeded, which the state may still read: the
	// log hands it the records of an entry before it answers the Append. free holds the
	// Commits to fill again.
	logged, spent, free []*log.Commit
	// due is the channel of SyncDue of the Writer.
	due chan struct{}
	// flight is the sync of w in progress, or nil. spare is the entry buffer that the
	// last flight gave back.
	flight *flight
	spare  log.Entry
}

// logFrame is what a logWriter read from its part of a frame before it writes it.
type logFrame struct {
	// skip is the predicate of the write, which also skips each key of the writer that
	// another writer claims.
	skip func(ChannelKey) bool
	// n is the number of samples of each series, or zero with no series to write.
	n int64
	// first and last are the stamps at the ends of the clock series, and step is the
	// smallest time between two of its stamps, or zero for one stamp.
	first, last telem.TimeStamp
	step        telem.TimeSpan
	// taking is true when the writer takes its clock, and held is true when skip holds
	// the clock.
	taking, held bool
}

// logRecord is a commit record in progress.
type logRecord struct {
	frame  int
	commit log.Commit
}

// logKey is the open segment of one key of a logWriter.
type logKey struct {
	ch   channel.Channel
	code telem.DataTypeCode
	h    *segment.Handle
	w    *segment.Writer
	id   uint64
	// rising is true once a write found that the open segment of the key holds no stamp
	// at or after its own. It turns false when the key gets a segment from the state or
	// another writer, and at the start of a stretch.
	rising bool
	// newDir is true for a key with no segment and no part until its directory is
	// durable.
	newDir bool
	// unclaimed is the refusal of a write of the key while another writer claims it.
	unclaimed error
	// committed is the committed stream length, and dirty is true when bytes since the
	// last sync are unsynced, or when the file is new.
	committed int64
	dirty     bool
	// frame is the last frame that held a series of the key.
	frame int
	// ranges holds the uncommitted samples of the key, oldest first. Only the last one
	// can be open. asked counts the first of them that the last commit of the key asked
	// to store.
	ranges []keyRange
	asked  int
	// dropped counts the samples of the key that a commit asked to store and that a
	// drop took out once none of them could store, for the report at Close.
	dropped uint32
	// unplaced counts the samples of the key that the writer wrote before its first
	// sample had a place and that a commit asked to store.
	unplaced uint32
	// whole counts the first ranges that the commit in progress stores whole, and split
	// the stored samples of the next range. When those samples end before the written
	// bytes of the segment, cut is true and point is their end.
	whole int
	split uint32
	cut   bool
	point segment.Point
}

// keyRange is a range of uncommitted samples of one key with consecutive alignments.
type keyRange struct {
	// frame is the write that started the range, which orders the commit records.
	frame       int
	alignment   telem.Alignment
	samples     uint32
	first, last telem.TimeStamp
	// stamped counts the first samples of a range of a writer that does not write its
	// clock whose stamps stampBatch read.
	stamped uint32
	// slot is the end of the range in the segment of the key, once closed.
	slot   log.Slot
	closed bool
	// from is the first stamp of the stored pointer that holds the stamp of the first
	// sample of a range of a writer that does not write its clock.
	from telem.TimeStamp
}

// openLogWriters opens a log writer for each group of cfg on the pointer log layout, or
// for its clock and channels when it has no group. It reads the channels of every group
// before it opens the first, and closes each writer that it opened when a later one
// fails. Before it picks a clock, it checks that every group can open, so an open that
// it refuses there takes no clock key.
func (db *DB) openLogWriters(
	ctx context.Context,
	cfg WriterConfig,
) ([]*logWriter, error) {
	groups := cfg.Groups
	if len(groups) == 0 {
		groups = []Group{{Keys: cfg.Channels, SyncClock: cfg.SyncClock}}
	}
	start, idle := cfg.Start, cfg.Start.IsZero()
	if idle {
		start = telem.NewTimeStamp(db.clock.Now())
	}
	if !cfg.Unstored {
		if err := db.restartError(); err != nil {
			return nil, err
		}
	}
	picks := false
	opens := make([]logGroup, len(groups))
	writers := make([]*logWriter, len(groups))
	lock, due := new(writerLock), make(chan struct{}, 1)
	clocks := sync.OnceValues(func() (set.Set[ChannelKey], error) {
		return db.engine.clocksOfOthers(groups)
	})
	named := cfg.Clock
	for i, g := range groups {
		cfg.Clock, cfg.Channels = named, lo.Uniq(g.Keys)
		var err error
		// A writer whose open picks its clock writes the stamps of that clock.
		if named != 0 {
			if err = db.checkStart(cfg); err != nil {
				return nil, err
			}
		}
		if g.TimeOf != 0 {
			if cfg.Clock, err = db.timeOfClock(g.TimeOf, start, i); err != nil {
				return nil, err
			}
		}
		if opens[i], err = db.newLogGroup(cfg, i, g.TimeOf, clocks); err != nil {
			return nil, err
		}
		opens[i].cfg.Start, opens[i].cfg.Idle = start, idle
		writers[i] = opens[i].w
		writers[i].syncClock, writers[i].lock, writers[i].due = g.SyncClock, lock, due
		picks = picks || cfg.Clock == 0
	}
	if err := sharedClock(groups, writers); err != nil {
		return nil, err
	}
	if picks {
		if !cfg.Unstored {
			if err := db.checkGroups(ctx, opens); err != nil {
				return nil, err
			}
		}
		if err := db.pickClocks(ctx, opens); err != nil {
			return nil, err
		}
	}
	if cfg.Unstored {
		return writers, nil
	}
	for i := range opens {
		err := db.openGroup(ctx, opens, i)
		if err == nil {
			continue
		}
		for _, opened := range slices.Backward(writers[:i]) {
			err = errors.Join(err, opened.close(context.WithoutCancel(ctx), true))
		}
		return nil, err
	}
	return writers, nil
}

// newLogGroup returns the group at index i of an open, whose writer writes the clock
// and the channels of cfg and is not open yet, against the samples of source when it is
// not zero. clocks gives clocksOfOthers of the open. The config of its state writer has
// no start. It holds db.mu only while it reads the channels of cfg, since the open of
// the state writer can wait.
func (db *DB) newLogGroup(
	cfg WriterConfig,
	i int,
	source ChannelKey,
	clocks func() (set.Set[ChannelKey], error),
) (logGroup, error) {
	w := &logWriter{
		e:          db.engine,
		clock:      cfg.Clock,
		history:    db.historyChanges.Notify,
		byKey:      make(map[ChannelKey]*logKey, len(cfg.Channels)),
		unstored:   cfg.Unstored,
		streamed:   cfg.Streamed,
		skipsLate:  cfg.SkipsLate,
		lastCommit: cfg.Start,
		start:      cfg.Start,
		fresh:      true,
	}
	w.skipHeldKeys = w.heldOrSkipped
	stateCfg, err := db.readLogChannels(w, cfg, i, source, clocks)
	if err != nil {
		return logGroup{}, err
	}
	return logGroup{w: w, cfg: stateCfg}, nil
}

// readLogChannels checks each key of cfg, the group at index i of an open, against
// the types of cfg and the segments of the key, puts the keys into w, and returns the
// config of its state writer with no start. The clock of a group with a source has no
// type to read. It returns ErrDBClosed when db is closed.
func (db *DB) readLogChannels(
	w *logWriter,
	cfg WriterConfig,
	i int,
	source ChannelKey,
	clocks func() (set.Set[ChannelKey], error),
) (state.WriterConfig, error) {
	picked, timed := cfg.Clock == 0, source != 0
	if err := db.checkWriterKeys(cfg, picked || timed); err != nil {
		return state.WriterConfig{}, err
	}
	refuse := func(key ChannelKey, msg string) error {
		return validate.PathedError(
			channel.Wrap(key, errors.Wrap(validate.ErrValidation, msg)),
			"groups", strconv.Itoa(i), "keys",
		)
	}
	var clock channel.Channel
	if !picked && !timed {
		clock = channel.Channel{
			Key:      cfg.Clock,
			DataType: cfg.Types[cfg.Clock],
			IsIndex:  true,
			Index:    cfg.Clock,
		}
		if clock.DataType != telem.TimestampT {
			return state.WriterConfig{}, channel.Wrap(cfg.Clock, errors.Wrap(
				validate.ErrValidation,
				"writer clock must be of type timestamp",
			))
		}
		data, err := db.engine.partFault(db.engine.timedByOther(cfg.Clock))
		if err != nil {
			return state.WriterConfig{}, err
		}
		if data {
			return state.WriterConfig{}, channel.Wrap(cfg.Clock, errors.Wrap(
				validate.ErrValidation,
				"writer clock has samples that another clock times",
			))
		}
	}
	keys := make([]state.WriterKey, 0, len(cfg.Channels))
	for _, key := range cfg.Channels {
		ch := channel.Channel{Key: key, DataType: cfg.Types[key], Index: cfg.Clock}
		// The clock of a group with a source is that of the source, which the group
		// does not write.
		if key == cfg.Clock && !timed {
			ch.IsIndex = true
		} else {
			own, err := db.engine.partFault(db.engine.storesOwnStamps(key))
			// An index channel with no segment yet is a clock only by the set that
			// SetRecordedClocks gave.
			own = own || db.anyRecorded(key)
			times := false
			if own && err == nil && (picked || timed) {
				var others set.Set[ChannelKey]
				others, err = clocks()
				times = others.Contains(key)
			}
			switch {
			case err != nil:
				return state.WriterConfig{}, err
			case times:
				return state.WriterConfig{}, refuse(
					key,
					"the channel holds the stored times of another channel of the open",
				)
			case own && (picked || timed):
				// The new samples of the key are data on the clock of the group. Its
				// older segments keep their own stamps.
			case own:
				return state.WriterConfig{}, channel.Wrap(key, errors.Wrapf(
					validate.ErrValidation,
					"channel is not timed by the writer clock <%d>",
					cfg.Clock,
				))
			}
		}
		lk := &logKey{
			ch:     ch,
			code:   telem.CodeOf(ch.DataType),
			newDir: !db.engine.known(key),
		}
		w.byKey[key] = lk
		w.keys = append(w.keys, lk)
		keys = append(keys, state.WriterKey{Key: key, DataType: uint8(lk.code)})
	}
	if _, ok := w.byKey[w.clock]; !ok && !picked {
		w.stamps = &placer{
			e:      db.engine,
			clock:  w.clock,
			start:  cfg.Start,
			stored: !cfg.Unstored,
		}
		if timed {
			w.stamps.source, w.stamps.opened = source, w.clock
			drops := db.engine.state.Drops()
			w.stamps.deleted = func() error { return db.sourceDeleted(source, drops) }
		} else {
			w.clockKey = &logKey{
				ch:     clock,
				code:   telem.CodeOf(clock.DataType),
				newDir: !db.engine.known(w.clock),
			}
		}
	}
	slices.SortStableFunc(w.keys, func(a, b *logKey) int {
		return boolOrder(b.ch.Key == w.clock) - boolOrder(a.ch.Key == w.clock)
	})
	return state.WriterConfig{
		Keys:       keys,
		Clock:      w.clock,
		Bounded:    cfg.Bounded,
		Inheriting: cfg.Inheriting,
		Drops:      db.engine.state.Drops(),
		Holder:     cfg.Holder,
	}, nil
}

// checkWriterKeys checks under db.mu that cfg gives a type for each of its keys, and
// for its clock unless noClock, and that no key is in a delete or in a directory that
// Open skipped. It returns ErrDBClosed when db is closed.
func (db *DB) checkWriterKeys(cfg WriterConfig, noClock bool) error {
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed.Load() {
		return ErrDBClosed
	}
	check := func(key ChannelKey) error {
		if _, ok := cfg.Types[key]; !ok {
			return validate.PathedError(channel.Wrap(key, errors.Wrap(
				validate.ErrValidation,
				"the writer gives no data type for the channel",
			)), "types")
		}
		if db.mu.skippedDirs.Contains(key) || db.deleteRunning(key) {
			return db.noChannelError(key)
		}
		return nil
	}
	if !noClock {
		if err := check(cfg.Clock); err != nil {
			return err
		}
	}
	for _, key := range cfg.Channels {
		if err := check(key); err != nil {
			return err
		}
	}
	return nil
}

// known reports whether the state holds a segment or a live part record of key.
func (e *engine) known(key ChannelKey) bool {
	ch := e.state.Channel(key)
	if ch == nil {
		return false
	}
	if ch.Oldest != 0 {
		return true
	}
	for range ch.All() {
		return true
	}
	return false
}

// timedByOther reports whether key holds segments and none of them hold the stamps of
// key itself, so that key is a channel that another clock times.
func (e *engine) timedByOther(key ChannelKey) (bool, error) {
	known, own, err := e.stamps(key)
	return known && !own, err
}

// clocksOfOthers returns the keys of groups that a live record of another key names as
// its clock, among the keys of groups and their sources. A part that it cannot read
// gives none, and goes to the error handler.
func (e *engine) clocksOfOthers(groups []Group) (set.Set[ChannelKey], error) {
	written := set.New[ChannelKey]()
	keys := make([]ChannelKey, 0, len(groups))
	for _, g := range groups {
		written.Add(g.Keys...)
		keys = append(append(keys, g.Keys...), g.TimeOf)
	}
	keys = lo.Uniq(keys)
	count := e.register()
	defer e.unregister(count)
	chs := make([]*state.Channel, len(keys))
	e.state.Load(keys, chs)
	others := set.New[ChannelKey]()
	for i, ch := range chs {
		if ch == nil {
			continue
		}
		named := func(clock ChannelKey) bool {
			return clock != keys[i] && written.Contains(clock)
		}
		var parted []ChannelKey
		if ch.Oldest != 0 {
			var err error
			// A large part gives the clocks of all its keys, so only the records of
			// this key can confirm one.
			parted, err = e.partClocks(ch, telem.TimeRangeZero)
			if err == nil && slices.ContainsFunc(parted, named) {
				parted, err = e.partClocks(ch, telem.TimeRangeMax)
			}
			if _, err = e.partFault(false, err); err != nil {
				return nil, err
			}
		}
		for _, clock := range slices.Concat(ch.Clocks(), parted) {
			if named(clock) {
				others.Add(clock)
			}
		}
	}
	return others, nil
}

// partFault returns found, or false with the error handler given err when err is the
// error of a part that the check of an open could not read, since a storage fault does
// not stop writes.
func (e *engine) partFault(found bool, err error) (bool, error) {
	if _, ok := errors.AsType[checkpoint.PartError](err); ok {
		e.errorHandler(err)
		return false, nil
	}
	return found, err
}

// openState opens the state writer of w on cfg, and takes over the open segments of its
// keys that the state hands over.
func (w *logWriter) openState(ctx context.Context, cfg state.WriterConfig) error {
	w.idle = cfg.Idle
	st, err := w.e.state.OpenWriter(ctx, cfg)
	if err != nil {
		return err
	}
	w.st = st
	if w.stamps != nil {
		w.stamps.st = st
	}
	w.readUnclaimed()
	if err = w.takeOver(w.keys, cfg.Start); err != nil {
		for _, lk := range w.keys {
			if lk.h != nil {
				err = errors.Join(err, lk.h.Close())
			}
		}
		return errors.Join(err, st.Close())
	}
	return nil
}

// takeOver appends to each open segment of keys that the state hands over. It cuts the
// proved loss of each short segment from every key of its clock, and returns the error
// of a refused cut with no segment sealed, so the next takeover checks them again. It
// seals a segment that is at a bound at start, and one that it cannot resume, which it
// reports: a file that it cannot open, or a tail that fails its check or its read. The
// key then starts a new segment.
func (w *logWriter) takeOver(keys []*logKey, start telem.TimeStamp) error {
	rd := segment.NewReader(nil)
	var checks tails
	var seals []takeoverSeal
	defer func() { checks.reportTakeover(w.e, seals) }()
	for _, lk := range keys {
		seg, held, err := w.st.Held(lk.ch.Key)
		if err != nil {
			return err
		}
		if !held {
			continue
		}
		pending := takeoverSeal{key: lk.ch.Key, id: seg.ID, issue: -1}
		if !w.e.bounds.Reached(seg, start) {
			failed, err := w.resume(rd, &checks, lk, seg)
			if err == nil {
				continue
			}
			pending.failed, pending.issue = failed, len(checks.errs)
			if _, bad := checks.damaged[seg.Clock][seg.ID]; bad {
				checks.errs = append(checks.errs, err)
			} else {
				checks.fail(seg.Clock, err)
			}
		}
		seals = append(seals, pending)
	}
	if len(checks.damaged) > 0 {
		if err := w.e.repairHeld(
			w.st,
			telem.TimeRange{Start: w.start, End: w.lastCommit},
			&checks,
		); err != nil {
			return err
		}
	}
	// A refused repair must leave the segment open for the next takeover.
	for i, pending := range seals {
		seal, err := w.st.Seal(pending.key)
		if err != nil {
			return err
		}
		seals[i].sealed = true
		w.entry.Add(&seal)
	}
	return nil
}

type takeoverSeal struct {
	key ChannelKey
	id  uint64
	// failed is what failed, when the writer could not resume the segment.
	failed string
	// issue is the index of the cause in the errors of the check, or -1 with none.
	issue  int
	sealed bool
}

func (t *tails) reportTakeover(e *engine, seals []takeoverSeal) {
	for _, s := range seals {
		if s.issue < 0 {
			continue
		}
		action := "cannot resume"
		if s.sealed {
			action = "sealed"
		}
		t.errs[s.issue] = errors.Wrapf(t.errs[s.issue],
			"%s segment %d of channel %d, whose %s", action, s.id, s.key, s.failed)
	}
	if len(t.damaged) > 0 {
		t.report(e, nil)
	} else {
		for _, err := range t.errs {
			e.errorHandler(err)
		}
	}
}

// resume leaves the file held only when the writer can append to it. With an error, it
// also returns what failed.
func (w *logWriter) resume(
	rd *segment.Reader,
	checks *tails,
	lk *logKey,
	seg state.Segment,
) (failed string, err error) {
	key := lk.ch.Key
	h, err := w.e.budget.OpenHeld(w.e.fs, segmentName(key, seg.ID))
	if err != nil {
		return "file cannot be opened", err
	}
	var sw *segment.Writer
	if seg.Length == 0 {
		failed = "writer cannot start"
		sw, err = segment.NewWriter(h, w.segmentConfig(lk, seg.ID))
	} else {
		c := w.e.committed(key, seg)
		var (
			from  int64
			short bool
		)
		if from, short, err = w.e.inspectTail(rd, h, c); short {
			checks.add(seg, from)
		}
		if err == nil {
			sw, err = segment.Resume(rd, h, c)
		}
		failed = "tail fails its check"
		if err != nil && !errors.Is(err, place.ErrCorrupt) {
			failed = "tail cannot be read"
		}
	}
	if err != nil {
		return failed, errors.Join(err, h.Close())
	}
	lk.h, lk.w, lk.id, lk.committed = h, sw, seg.ID, int64(seg.Length)
	lk.rising = false
	return "", nil
}

func (w *logWriter) segmentConfig(lk *logKey, id uint64) segment.Config {
	return segment.Config{
		DB:       w.e.db,
		ID:       id,
		DataType: uint8(lk.code),
		Clock:    w.clock,
		Variable: lk.ch.DataType.IsVariable(),
	}
}

func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}

// check checks the series of fr for the keys of w before a write changes anything, and
// keeps what it read for settle, claim, and write. A skipped clock skips every key.
func (w *logWriter) check(fr Frame) error {
	w.excluded = w.excluded[:0]
	w.frames++
	in := logFrame{skip: w.in.skip}
	clock, n, err := w.validate(fr)
	if err != nil {
		return err
	}
	in.n = n
	in.taking = n > 0 && w.clockKey != nil && w.clockKey.frame == w.frames
	if n > 0 && (w.stamps == nil || in.taking) {
		if in.skip != nil && in.skip(w.clock) {
			in.held, in.taking = true, false
		} else if in.first, in.last, in.step, err = w.checkOrder(clock); err != nil {
			return err
		}
	}
	w.in = in
	return nil
}

// settle commits the samples that w wrote against the stored stamps of its clock, with
// no skip, when the checked frame takes the clock. A write settles every writer of its
// frame before one of them claims.
func (w *logWriter) settle(ctx context.Context) error {
	if !w.in.taking {
		return nil
	}
	_, _, err := w.commit(ctx, nil)
	return err
}

// claim takes the clock that the checked frame takes, starts the claims of a writer
// with no start, and moves the claims of a writer of its clock back to a first write
// before its start.
func (w *logWriter) claim(ctx context.Context) error {
	if w.in.n == 0 || w.in.held {
		return nil
	}
	if w.in.taking {
		if err := w.takeClock(ctx, w.in.first); err != nil {
			return err
		}
	}
	if w.skipsLate && !w.unstored && w.st != nil && w.stamps == nil {
		return w.claimRoom(ctx)
	}
	if w.idle {
		if err := w.st.ClaimFrom(ctx, w.in.first); err != nil {
			return err
		}
		w.idle, w.start = false, w.in.first
	} else if w.st != nil && w.stamps == nil && w.in.first < w.start {
		if err := w.st.ClaimFrom(ctx, w.in.first); err != nil {
			return err
		}
		w.start = w.in.first
	}
	return nil
}

// claimRoom claims the time of the checked frame. A frame that comes after stored
// samples that w has not passed ends the stretch, since the time of a stretch holds no
// sample of another one. claimRoom fails with a LateError, and claims nothing, when
// stored data reaches the time of the frame.
func (w *logWriter) claimRoom(ctx context.Context) error {
	first, last := w.in.first, w.in.last
	if w.number != 0 && last < w.room {
		return nil
	}
	room, err := w.st.ClaimFor(ctx, first, last)
	if taken, ok := errors.AsType[state.TakenError](err); ok {
		return newLate(w.named(), first, taken.Last, w.timeError(err))
	} else if err != nil {
		return err
	}
	if w.number != 0 {
		refused, err := w.endStretch(ctx, w.in.skip, nil)
		if err != nil {
			return err
		}
		if refused {
			w.in.held = true
			return nil
		}
	}
	w.room = room
	if w.idle || first < w.start {
		w.idle, w.start = false, first
	}
	return nil
}

// write writes the series of fr, the checked frame, for the keys of w, except the keys
// that its predicate skips.
func (w *logWriter) write(ctx context.Context, fr Frame) (Frame, bool, error) {
	w.landed = false
	fr, skipped, err := w.writeKeys(ctx, fr)
	skipped = skipped || (w.adapt != nil && w.adapt.cut)
	if err == nil && w.landed {
		w.writeSkipped = false
	} else if err == nil && skipped {
		w.writeSkipped = true
	}
	return fr, skipped, err
}

// writeKeys writes as write does.
func (w *logWriter) writeKeys(ctx context.Context, fr Frame) (Frame, bool, error) {
	skip, n, first, last := w.in.skip, w.in.n, w.in.first, w.in.last
	if n == 0 {
		return fr, false, nil
	}
	if w.in.held {
		for _, k := range fr.RawKeys() {
			if _, ok := w.byKey[k]; ok || k == w.clock {
				w.excluded = append(w.excluded, k)
			}
		}
		return fr.ExcludeKeys(w.excluded), true, nil
	}
	if w.stamps != nil {
		return w.writeData(ctx, fr, uint32(n), skip)
	}
	if refused, err := w.stretch(ctx, n, first, skip); err != nil || refused {
		return fr, refused, err
	}
	alignment := telem.NewAlignment(w.number, w.next)
	tr := telem.TimeRange{Start: first, End: last + 1}
	for i, k := range fr.RawKeys() {
		lk, ok := w.byKey[k]
		if !ok || fr.ShouldExcludeRaw(i) {
			continue
		}
		if k != w.clock && skip != nil && skip(k) {
			lk.closeRange()
			w.excluded = append(w.excluded, k)
			continue
		}
		if !lk.rising {
			if err := w.rise(lk, first); err != nil {
				return fr, false, err
			}
		}
		w.track(lk, alignment, uint32(n), first, last, 0)
		s := fr.RawSeriesAt(i)
		if !w.unstored {
			if err := w.append(ctx, lk, s.Data); err != nil {
				w.putBack()
				return fr, false, err
			}
		}
		s.Alignment, s.TimeRange = alignment, tr
		fr.SetRawSeriesAt(i, s)
	}
	if w.samples == 0 {
		w.from, w.first = w.next, first
	}
	w.end = last
	w.advance(first, last, w.in.step)
	w.samples += uint32(n)
	w.next += uint32(n)
	if !w.unstored {
		w.st.Publish(telem.NewAlignment(w.number, w.next))
	}
	return fr.ExcludeKeys(w.excluded), len(w.excluded) > 0, nil
}

// takeClock makes w, a writer of data against the stored stamps of its clock, a writer
// of its clock from first, the first stamp of the current write. The take ends the
// writes of w against the stored stamps, so settle runs first. It claims the clock as
// an open at first does, and returns the error of that open. The pin of the clock stays
// until a sync makes the commits before first durable, and that sync waits for their
// stamps. With no such commit pending, the pin goes at once.
func (w *logWriter) takeClock(ctx context.Context, first telem.TimeStamp) error {
	w.dropHeld(droppedAtTake)
	lk := w.clockKey
	if !w.unstored {
		if err := w.st.TakeClock(ctx, first, uint8(lk.code)); err != nil {
			return err
		}
	}
	w.keys = slices.Insert(w.keys, 0, lk)
	w.byKey[w.clock] = lk
	w.against = len(w.logged)
	w.stamps, w.clockKey = nil, nil
	if w.unstored {
		return nil
	}
	if err := w.takeOver([]*logKey{lk}, first); err != nil {
		return err
	}
	if w.against == 0 {
		return w.st.Unpin()
	}
	w.pinned = true
	return nil
}

// smallerStep returns the smaller of two steps, of which zero is an unknown one.
func smallerStep(a, b telem.TimeSpan) telem.TimeSpan {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

// advance makes last the last stamp of w after a write of stamps from first, of which
// step is the smallest time between two, or zero for one stamp.
func (w *logWriter) advance(first, last telem.TimeStamp, step telem.TimeSpan) {
	if w.known {
		step = smallerStep(step, telem.TimeSpan(first-w.last))
	}
	w.step = smallerStep(w.step, step)
	w.last, w.known = last, true
}

// stretch makes room for n samples from the stamp first in the stretch of w. It starts
// a new stretch when w has none, or when n samples would pass the 2^32 - 1 samples of
// one, after a commit of the uncommitted range with skip. The first stretch of a
// session goes on with the stretch that the clock kept when the state allows it and the
// kept stretch has room for n samples. It returns true when skip refuses that commit.
func (w *logWriter) stretch(
	ctx context.Context,
	n int64,
	first telem.TimeStamp,
	skip func(ChannelKey) bool,
) (bool, error) {
	if w.number != 0 && uint64(w.next)+uint64(n) > math.MaxUint32 {
		if refused, err := w.endStretch(ctx, skip, nil); err != nil || refused {
			return refused, err
		}
	}
	if w.number != 0 {
		return false, nil
	}
	w.next, w.since = 0, 0
	for _, lk := range w.keys {
		lk.rising = false
	}
	if w.unstored {
		a, err := w.e.unstored.Next()
		w.number = a.DomainIndex()
		return false, err
	}
	if w.fresh {
		w.fresh = false
		kept, continues, err := w.st.Continue(first, n)
		if err != nil {
			return false, err
		}
		w.follow(kept, continues, first)
		if continues {
			w.number, w.next, w.since = kept.Number, kept.Next, kept.Last+1
			return false, nil
		}
	}
	var err error
	w.number, err = w.st.NewAlignment()
	return false, err
}

// follow takes the last stamp and step of kept, the stretch that the clock kept, when
// it has one and first, the first stamp of the session, comes after its last stamp. A
// gap that the step of kept judged a break, when continues is false, never becomes a
// step.
func (w *logWriter) follow(kept state.Stretch, continues bool, first telem.TimeStamp) {
	if kept.Number == 0 || first <= kept.Last {
		return
	}
	w.last, w.step, w.known = kept.Last, kept.Step, true
	if !continues && kept.Step != 0 {
		w.step, w.known = 0, false
	}
}

// validate checks the series of fr for the keys of w: exactly one per key, of the key's
// type, and all of one length. A series of the clock of a writer that does not write
// its clock counts as a key of w. It returns the clock series and the length, or zero
// when fr holds no series of w.
func (w *logWriter) validate(fr Frame) (telem.Series, int64, error) {
	var (
		clock telem.Series
		n     int64 = -1
		count int
	)
	for i, k := range fr.RawKeys() {
		lk, ok := w.byKey[k]
		if !ok && k == w.clock && w.clockKey != nil {
			lk, ok = w.clockKey, true
		}
		if !ok || fr.ShouldExcludeRaw(i) {
			continue
		}
		s := fr.RawSeriesAt(i)
		// The clock takes int64 stamps too.
		if err := lk.ch.ValidateSeries(s); err != nil {
			if key := w.timed(); k == w.clock && key != k {
				return clock, 0, channel.Wrap(key, errors.Wrap(err, "time"))
			}
			return clock, 0, channel.Wrap(k, err)
		}
		if lk.frame == w.frames {
			return clock, 0, oneSeriesPerChannelError(w.subject(k))
		}
		lk.frame = w.frames
		if n == -1 {
			n = s.Len()
		} else if s.Len() != n {
			key, of := w.subject(k)
			return clock, 0, sameLengthForAllSeriesError(key, of, n, s)
		}
		if k == w.clock {
			clock = s
		}
		count++
	}
	if n <= 0 {
		return clock, 0, nil
	}
	if w.adapt != nil {
		return w.adapt.present(w, clock, n, count)
	}
	want := len(w.keys)
	if w.clockKey != nil && w.clockKey.frame == w.frames {
		want++
	}
	if count != want {
		return clock, 0, w.missingError()
	}
	return clock, n, nil
}

// missingError returns the error for a frame of the current write that leaves out a key
// of w.
func (w *logWriter) missingError() error {
	for _, lk := range w.keys {
		if lk.frame == w.frames {
			continue
		}
		data := make([]ChannelKey, 0, len(w.keys))
		for _, d := range w.keys {
			if d.ch.Key != w.clock {
				data = append(data, d.ch.Key)
			}
		}
		return missingChannelError(w.clock, lk.ch.Key, data)
	}
	return nil
}

// timed returns the channel that an error of the stamps of the current write names,
// since a clock has no name: the first data channel of w in the write, or else of w. It
// returns the clock for a writer of a clock alone.
func (w *logWriter) timed() ChannelKey {
	key := w.clock
	for _, lk := range w.keys {
		if lk.ch.Key == w.clock {
			continue
		}
		if lk.frame == w.frames {
			return lk.ch.Key
		}
		if key == w.clock {
			key = lk.ch.Key
		}
	}
	return key
}

// timeError returns err, an error of the stamps of the current write, with the name of
// a channel that they time.
func (w *logWriter) timeError(err error) error { return channel.Wrap(w.timed(), err) }

// subject returns the channel that an error of the series of key names, and the word
// for what the series holds.
func (w *logWriter) subject(key ChannelKey) (ChannelKey, string) {
	if named := w.timed(); key == w.clock && named != key {
		return named, "time"
	}
	return key, "channel"
}

// checkOrder returns the first and last stamps of the clock series s, and the smallest
// time between two of them that follow each other, or zero when s has one stamp. For a
// writer that stores samples, the stamps must rise strictly, from after the last stamp
// of the stretch.
func (w *logWriter) checkOrder(
	s telem.Series,
) (first, last telem.TimeStamp, step telem.TimeSpan, err error) {
	prev := w.last
	for i := range int(s.Len()) {
		stamp := s.ValueAt[telem.TimeStamp](i)
		if !w.unstored && (i > 0 || w.number != 0) && stamp <= prev {
			err := w.timeError(errors.Wrapf(
				validate.ErrValidation,
				"time out of order: timestamp %v at sample %d must be after %v",
				stamp,
				i,
				prev,
			))
			if !w.skipsLate {
				return 0, 0, 0, err
			}
			return 0, 0, 0, newLate(w.named(), stamp, prev, err)
		}
		// A time range ends after its last stamp, so none holds the largest one.
		if stamp == telem.TimeStampMax {
			return 0, 0, 0, w.timeError(errors.Wrapf(
				validate.ErrValidation,
				"stamp %v must be before %v",
				stamp,
				telem.TimeStampMax,
			))
		}
		if i == 0 {
			first = stamp
		} else {
			step = smallerStep(step, telem.TimeSpan(stamp-prev))
		}
		prev = stamp
	}
	return first, prev, step, nil
}

// append appends p to the open segment of lk, which it creates first when lk has none.
func (w *logWriter) append(ctx context.Context, lk *logKey, p []byte) error {
	if !w.waited {
		select {
		case <-w.e.ready:
		case <-ctx.Done():
			return ctx.Err()
		}
		w.waited = true
	}
	if lk.w == nil {
		id, err := w.st.NewSegment(lk.ch.Key)
		if err != nil {
			return err
		}
		if lk.newDir {
			if err = w.e.makeKeyDir(lk.ch.Key); err != nil {
				return err
			}
			lk.newDir = false
		}
		h, err := w.e.budget.CreateHeld(w.e.fs, segmentName(lk.ch.Key, id))
		if err != nil {
			return err
		}
		sw, err := segment.NewWriter(h, w.segmentConfig(lk, id))
		if err != nil {
			return errors.Join(err, h.Close())
		}
		// The log holds no Create of a segment whose file the writer cannot use.
		w.entry.Add(&log.Create{
			Segment:  id,
			Key:      lk.ch.Key,
			Clock:    w.clock,
			Version:  segmentVersion,
			DataType: uint8(lk.code),
		})
		lk.h, lk.w, lk.id, lk.committed = h, sw, id, 0
		// The log must not name the file before its directory entry is durable, also
		// when the write below fails.
		lk.dirty = true
	}
	if err := lk.w.Write(p); err != nil {
		return channel.Wrap(lk.ch.Key, err)
	}
	lk.dirty = true
	return nil
}

// track adds n samples at alignment a, stamped from first to last, to the ranges of lk.
// A range of a writer that does not write its clock has no stamps until its commit, and
// from is the first stamp of the stored pointer that holds the stamp at a. It runs
// before their bytes reach the segment of lk.
func (w *logWriter) track(
	lk *logKey,
	a telem.Alignment,
	n uint32,
	first, last, from telem.TimeStamp,
) {
	w.landed = true
	if i := len(lk.ranges) - 1; i >= 0 && !lk.ranges[i].closed &&
		lk.ranges[i].alignment.AddSamples(lk.ranges[i].samples) == a {
		lk.ranges[i].samples += n
		lk.ranges[i].last = last
		return
	}
	lk.closeRange()
	lk.ranges = append(lk.ranges, keyRange{
		frame:     w.frames,
		alignment: a,
		samples:   n,
		first:     first,
		last:      last,
		from:      from,
	})
}

// closeRange closes the open range of lk at the end of the bytes in its segment.
func (lk *logKey) closeRange() {
	i := len(lk.ranges) - 1
	if i < 0 || lk.ranges[i].closed {
		return
	}
	r := &lk.ranges[i]
	r.closed = true
	if lk.w != nil {
		r.slot.Segment = lk.id
		r.slot.Length, r.slot.TailCRC = lk.w.Pending()
	}
}

// putBack puts every segment back to its last commit, and ends the stretch.
func (w *logWriter) putBack() {
	for _, lk := range w.keys {
		if lk.w != nil {
			lk.w.PutBack()
		}
		lk.ranges, lk.asked = lk.ranges[:0], 0
	}
	w.samples = 0
	w.resetStretch()
}

// commit makes uncommitted samples visible, and returns the end of the last commit of
// the clock's samples. When skip holds the clock with samples, it commits nothing.
// Otherwise it commits the samples of each key that skip does not hold, and keeps the
// samples of a held key for a later commit. It returns true when skip holds a key with
// samples. It reports to history each key whose committed samples lie before data that
// readers see. It neither syncs nor logs: when it seals a segment or fills an entry, it
// sends on due, and the next sync logs the records.
func (w *logWriter) commit(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	held, err := w.commitVisible(ctx, skip)
	if err != nil {
		return 0, false, err
	}
	if len(w.batch) == 0 {
		return w.lastCommit, held, nil
	}
	rolled, err := w.roll(ctx)
	if err == nil && w.queueFull() {
		rolled = true
	}
	if rolled {
		w.signalDue()
	}
	return w.lastCommit, held, err
}

// queueFull queues the entry of w when it fills, and returns true when it does.
func (w *logWriter) queueFull() bool {
	if int64(len(w.entry.Bytes())) <= w.e.entryLimit {
		return false
	}
	w.queued = append(w.queued, w.entry)
	w.entry = log.Entry{}
	return true
}

// signalDue sends on the channel of SyncDue, unless it holds a value.
func (w *logWriter) signalDue() {
	select {
	case w.due <- struct{}{}:
	default:
	}
}

// commitVisible commits as commit does, and neither seals nor syncs. It leaves batch
// empty when it commits nothing.
func (w *logWriter) commitVisible(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (bool, error) {
	w.batch = w.batch[:0]
	if w.stamps != nil && w.stamps.err != nil {
		if w.failed == nil {
			w.failed = w.stamps.err
			w.putBack()
		}
		return false, w.failed
	}
	if w.stamps != nil {
		if err := w.placeEarly(ctx); err != nil {
			return false, err
		}
	}
	// clock is nil for a writer that does not write its clock.
	var clock *logKey
	if w.stamps == nil {
		clock = w.keys[0]
	}
	if clock != nil && skip != nil && len(clock.ranges) > 0 && skip(w.clock) {
		return true, nil
	}
	held := w.fillBatch(clock, skip)
	if len(w.batch) == 0 {
		return held, nil
	}
	final, err := w.stampBatch()
	if err == nil && !w.unstored {
		var stores bool
		if stores, err = w.prefix(); err == nil && stores {
			err = w.commitRanges(ctx)
		}
	}
	if err != nil {
		w.putBack()
		return false, err
	}
	var left uint32
	for _, lk := range w.batch {
		left = max(left, w.keep(lk))
	}
	if left > 0 && final {
		w.dropFinal()
		left = 0
	}
	// A commit leaves out of samples the keys that skip held, so a later commit of such
	// a key can raise the end of a writer of data with no write since.
	if w.samples > 0 || w.stamps != nil {
		end := w.end + 1
		// The end of a writer of data stays at its last commit when the clock does not
		// stamp its samples.
		if w.stamps != nil {
			end = max(end, w.lastCommit)
		}
		w.samples, w.lastCommit, w.since = left, end, end
	}
	return held, nil
}

// fillBatch sets batch to the keys with samples that skip does not hold, and closes the
// open range of each. It does not ask skip for clock. It returns true when skip holds a
// key with samples.
func (w *logWriter) fillBatch(clock *logKey, skip func(ChannelKey) bool) bool {
	w.batch, w.withheld = w.batch[:0], w.withheld[:0]
	for _, lk := range w.keys {
		if len(lk.ranges) == 0 {
			continue
		}
		if lk != clock && skip != nil && skip(lk.ch.Key) {
			w.withheld = append(w.withheld, lk.ch.Key)
			continue
		}
		lk.closeRange()
		w.batch = append(w.batch, lk)
	}
	return len(w.withheld) > 0
}

// prefix sets the samples of each key of batch that the commit stores: every range of a
// writer of its clock, and the stamped prefix that stampBatch set for a writer that
// does not write its clock. It sets the point at the end of those samples when they end
// before the written bytes of the segment. It returns true when the commit stores a
// sample.
func (w *logWriter) prefix() (bool, error) {
	stores := false
	for _, lk := range w.batch {
		if w.stamps == nil {
			lk.whole, lk.split = len(lk.ranges), 0
		}
		lk.cut = false
		if lk.whole == 0 && lk.split == 0 {
			continue
		}
		stores = true
		end := lk.committed
		if lk.whole > 0 {
			end = int64(lk.ranges[lk.whole-1].slot.Length)
		}
		if lk.split > 0 {
			var err error
			if end, err = w.after(lk, end, lk.split); err != nil {
				return false, err
			}
		}
		if end == lk.w.Len() {
			continue
		}
		p, err := lk.w.PointAt(end)
		if err != nil {
			return false, err
		}
		lk.cut, lk.point = true, p
	}
	return stores, nil
}

// after returns the stream length after the n samples of lk that start at stream length
// from in its segment.
func (w *logWriter) after(lk *logKey, from int64, n uint32) (int64, error) {
	if lk.ch.DataType.IsVariable() {
		return lk.w.After(from, n)
	}
	return from + int64(n)*int64(lk.ch.DataType.Density()), nil
}

// keep marks the bytes of lk that the commit stored as committed, and keeps its other
// ranges for a later commit. The commit asked for each kept range. It returns the
// number of kept samples.
func (w *logWriter) keep(lk *logKey) uint32 {
	if w.unstored {
		lk.ranges, lk.asked = lk.ranges[:0], 0
		return 0
	}
	if lk.w != nil {
		if lk.cut {
			lk.w.CommitTo(lk.point)
			lk.committed = int64(lk.point.Length)
		} else if (lk.whole > 0 || lk.split > 0) && lk.w.Len() != lk.committed {
			length, _ := lk.w.Commit()
			lk.committed = int64(length)
		}
	}
	rest := lk.ranges[lk.whole:]
	if lk.split > 0 {
		r := &rest[0]
		r.alignment = r.alignment.AddSamples(lk.split)
		r.samples -= lk.split
	}
	lk.ranges = lk.ranges[:copy(lk.ranges, rest)]
	lk.asked, lk.whole, lk.split, lk.cut = len(lk.ranges), 0, 0, false
	var left uint32
	for _, r := range lk.ranges {
		left += r.samples
	}
	return left
}

// commitRanges commits the samples of the keys of batch that prefix set, with one
// record for each range that keys share, in the order of the writes that started them,
// and of the stamps within one write. The state takes the records of a key only in the
// order of its bytes. The state makes all of the records visible or none, and the entry
// takes them only once it does.
func (w *logWriter) commitRanges(ctx context.Context) error {
	w.records = w.records[:0]
	add := func(r *keyRange) {
		rec := w.record(r)
		rec.commit.Slots = append(rec.commit.Slots, r.slot)
	}
	for _, lk := range w.batch {
		for i := range lk.whole {
			add(&lk.ranges[i])
		}
		if lk.split > 0 {
			head := lk.ranges[lk.whole]
			head.samples = lk.split
			head.slot = log.Slot{
				Segment: lk.id,
				Length:  lk.point.Length,
				TailCRC: lk.point.TailCRC,
			}
			add(&head)
		}
	}
	slices.SortStableFunc(w.records, func(a, b logRecord) int {
		return cmp.Or(
			cmp.Compare(a.frame, b.frame),
			cmp.Compare(a.commit.First, b.commit.First),
		)
	})
	w.commits = w.commits[:0]
	for i := range w.records {
		rec := &w.records[i]
		slices.SortFunc(rec.commit.Slots, func(a, b log.Slot) int {
			return cmp.Compare(a.Segment, b.Segment)
		})
		w.commits = append(w.commits, w.commitOf(&rec.commit))
	}
	backfills, err := w.st.Commit(w.withheld, w.commits...)
	if err != nil {
		return err
	}
	w.reclaim()
	for _, b := range backfills {
		c := w.commits[b.Commit]
		if b.Uncertain && !w.e.partAfter(b.Key, telem.TimeStamp(c.Last)+1) {
			continue
		}
		// A commit that goes on in a stretch changes the time from the end of the
		// commit before it.
		start := telem.TimeStamp(c.First)
		if w.stamps == nil && w.samples > 0 && start == w.first && w.since != 0 {
			start = w.since
		}
		w.history(ctx, HistoryChange{
			Key:       b.Key,
			TimeRange: start.Range(telem.TimeStamp(c.Last) + 1),
		})
	}
	for _, c := range w.commits {
		w.entry.Add(c)
		w.logged = append(w.logged, c)
	}
	return nil
}

// commitOf returns a Commit that holds the fields of rec, from free when it holds one.
func (w *logWriter) commitOf(rec *log.Commit) *log.Commit {
	var c *log.Commit
	if n := len(w.free); n > 0 {
		c, w.free = w.free[n-1], w.free[:n-1]
	} else {
		c = new(log.Commit)
	}
	slots := c.Slots[:0]
	slots = append(slots, rec.Slots...)
	*c = *rec
	c.Slots = slots
	return c
}

// reclaim frees the spent Commits after a state commit that succeeded. The state runs
// its calls in order, so the commit ran after each request that reads the records of an
// entry that the log answered before it. A commit that the state refuses can return
// while the state still runs those requests, so an error frees nothing. A build with
// invariants empties each freed Commit, so a later read of it fails the state.
func (w *logWriter) reclaim() {
	if invariants.Enabled {
		for _, c := range w.spent {
			*c = log.Commit{Slots: c.Slots[:0]}
		}
	}
	w.free = append(w.free, w.spent...)
	clear(w.spent)
	w.spent = w.spent[:0]
}

// resetEntry empties the entry and the queue, and makes their Commits spent.
func (w *logWriter) resetEntry() {
	w.entry.Reset()
	clear(w.queued)
	w.queued = w.queued[:0]
	w.spent = append(w.spent, w.logged...)
	clear(w.logged)
	w.logged = w.logged[:0]
	w.against = 0
}

// record returns the record in progress of r, which it starts when no record holds the
// range of r.
func (w *logWriter) record(r *keyRange) *logRecord {
	for i := range w.records {
		rec := &w.records[i]
		if rec.frame == r.frame && rec.commit.Alignment == uint64(r.alignment) &&
			rec.commit.Samples == r.samples {
			return rec
		}
	}
	if len(w.records) < cap(w.records) {
		w.records = w.records[:len(w.records)+1]
	} else {
		w.records = append(w.records, logRecord{})
	}
	rec := &w.records[len(w.records)-1]
	rec.frame = r.frame
	rec.commit = log.Commit{
		Samples:   r.samples,
		Alignment: uint64(r.alignment),
		First:     int64(r.first),
		Last:      int64(r.last),
		Slots:     rec.commit.Slots[:0],
	}
	return rec
}

// roll seals each segment that its last commit took to a bound, and carries the
// uncommitted samples of its key to a new segment, as carry does. A key with none gets
// its new segment at its next write. The next sync logs the Seals, and a take back
// after a failed sync takes the segments back to their durable length. It returns true
// when it sealed a segment.
func (w *logWriter) roll(ctx context.Context) (bool, error) {
	rolled := false
	for lk := range w.claimed() {
		if !w.full(lk) {
			continue
		}
		if err := w.carry(ctx, lk); err != nil {
			return rolled, err
		}
		rolled = true
	}
	return rolled, nil
}

// claimed returns each key of w and each key that it holds and does not write. Those
// that another writer claims have no open segment.
func (w *logWriter) claimed() iter.Seq[*logKey] {
	return func(yield func(*logKey) bool) {
		for _, lk := range w.keys {
			if !yield(lk) {
				return
			}
		}
		for _, lk := range w.extra {
			if !yield(lk) {
				return
			}
		}
	}
}

// carry seals the segment of lk at its committed length, and writes the bytes of the
// uncommitted ranges of lk to a new segment, where each closed range takes its slot. A
// failed write puts back every segment, as a failed write of a frame does.
func (w *logWriter) carry(ctx context.Context, lk *logKey) error {
	if len(lk.ranges) == 0 {
		return w.seal(lk)
	}
	var err error
	if w.tail, err = lk.w.Uncommitted(w.tail); err != nil {
		return err
	}
	committed := lk.committed
	if err = w.seal(lk); err != nil {
		return err
	}
	var at int64
	for i := range lk.ranges {
		r := &lk.ranges[i]
		end := int64(len(w.tail))
		if r.closed {
			end = int64(r.slot.Length) - committed
		}
		if err = w.append(ctx, lk, w.tail[at:end]); err != nil {
			w.putBack()
			return err
		}
		at = end
		if r.closed {
			r.slot.Segment = lk.id
			r.slot.Length, r.slot.TailCRC = lk.w.Pending()
		}
	}
	return nil
}

// rise seals the open segment of lk when it holds a stamp at or after first, the first
// stamp of a write, so the stamps of each segment rise. A repair relies on that to find
// the stamps of a lost commit. A writer can hold such a segment when it gained the key
// after later samples, when its claim moved back, or when it ended a stretch. lk has no
// uncommitted samples then.
func (w *logWriter) rise(lk *logKey, first telem.TimeStamp) error {
	lk.rising = true
	seg, ok := w.openSegment(lk)
	if !ok {
		return nil
	}
	if last, ok := seg.Pointers.Last(); !ok || last.Last < first {
		return nil
	}
	if err := w.seal(lk); err != nil {
		return err
	}
	w.signalDue()
	return nil
}

// full returns true when the segment of lk is at a bound at its last stamp.
func (w *logWriter) full(lk *logKey) bool {
	seg, ok := w.openSegment(lk)
	if !ok {
		return false
	}
	last, ok := seg.Pointers.Last()
	if !ok {
		return w.e.bounds.Reached(seg, 0)
	}
	return w.e.bounds.Reached(seg, last.Last)
}

// openSegment returns the open segment that w holds for lk, or false when it holds
// none. A Drop of the key can take the segment out of the state at any time.
func (w *logWriter) openSegment(lk *logKey) (state.Segment, bool) {
	if lk.w == nil {
		return state.Segment{}, false
	}
	ch := w.e.state.Channel(lk.ch.Key)
	if ch == nil {
		return state.Segment{}, false
	}
	return ch.OpenSegment(lk.id)
}

func (w *logWriter) seal(lk *logKey) error {
	seal, err := w.st.Seal(lk.ch.Key)
	if err != nil {
		return err
	}
	w.entry.Add(&seal)
	w.sealed = append(w.sealed, keyedHandle{key: lk.ch.Key, h: lk.h})
	lk.h, lk.w = nil, nil
	return nil
}

// keyedHandle is a segment file of the channel key, sealed or open, that a sync must
// still make durable. A failed sync names the key.
type keyedHandle struct {
	key ChannelKey
	h   *segment.Handle
}

// endStretch commits, then breaks the stretch of a writer of its clock. A writer that
// does not write its clock leaves the stretches of the clock. When skip holds a key, it
// commits nothing, keeps the stretch, and returns true. When keep holds a key after the
// commit, it keeps the stretch and returns true.
func (w *logWriter) endStretch(
	ctx context.Context,
	skip, keep func(ChannelKey) bool,
) (bool, error) {
	w.writeSkipped = false
	if _, skipped, err := w.commit(ctx, skip); err != nil || skipped {
		return skipped, err
	}
	if w.stamps != nil {
		return false, nil
	}
	if keep != nil && slices.ContainsFunc(w.keys, func(lk *logKey) bool {
		return keep(lk.ch.Key)
	}) {
		return true, nil
	}
	return false, w.breakStretch()
}

// breakStretch makes the next write start a new stretch, and keeps the gap across the
// break from becoming a step. A writer that has not written drops the stretch that the
// clock kept.
func (w *logWriter) breakStretch() error {
	w.resetStretch()
	return w.dropKept()
}

func (w *logWriter) resetStretch() {
	w.number, w.last, w.step, w.known = 0, 0, 0, false
	if !w.unstored {
		w.st.Publish(0)
	}
}

// find returns the key of w with key k, also one that w does not write, or nil.
func (w *logWriter) find(k ChannelKey) *logKey {
	if lk, ok := w.byKey[k]; ok {
		return lk
	}
	for _, lk := range w.extra {
		if lk.ch.Key == k {
			return lk
		}
	}
	return nil
}

// holdsClock returns true when w writes its clock and claims it.
func (w *logWriter) holdsClock() bool {
	lk, ok := w.byKey[w.clock]
	return ok && lk.unclaimed == nil
}

// movable returns the keys of w that a handoff of keys to to moves, and whether that is
// the whole clock: every key that w claims when w holds the clock and keys hold it, or
// when there are no keys and to writes the clock. Otherwise it is each of keys that w
// claims and that to writes and does not claim. With no keys, it is each such key of
// to.
func (w *logWriter) movable(to *logWriter, keys []ChannelKey) ([]*logKey, bool) {
	var moved []*logKey
	_, writes := to.byKey[w.clock]
	asked := slices.Contains(keys, w.clock) || (len(keys) == 0 && writes)
	if w.holdsClock() && asked {
		for lk := range w.claimed() {
			if lk.unclaimed == nil {
				moved = append(moved, lk)
			}
		}
		return moved, true
	}
	for _, dst := range to.keys {
		if dst.unclaimed == nil ||
			(len(keys) > 0 && !slices.Contains(keys, dst.ch.Key)) {
			continue
		}
		if lk := w.find(dst.ch.Key); lk != nil && lk.unclaimed == nil {
			moved = append(moved, lk)
		}
	}
	return moved, false
}

// handTo moves moved, keys that w claims, with their open segments, to to, after the
// state moves them. With whole, they are every key of the clock: to then takes the
// records that w has not logged ahead of its own, and w and to start a new stretch.
// Otherwise w must have logged every record. w has no uncommitted sample of the keys.
// w seals, and does not move, the open segment of a key that to writes in another data
// type: to starts a new segment of the key in its own type. It returns false, and moves
// nothing, where state.Writer.HandTo does, after the Seals of a whole move.
func (w *logWriter) handTo(
	ctx context.Context,
	to *logWriter,
	moved []*logKey,
	whole bool,
) (bool, error) {
	retyped := func(lk *logKey) bool {
		dst, writes := to.byKey[lk.ch.Key]
		return lk.h != nil && writes && dst.code != lk.code
	}
	if whole {
		if err := w.breakStretch(); err != nil {
			return false, err
		}
		// to logs the Seals with the records that giveClock gives it.
		for _, lk := range moved {
			if retyped(lk) {
				if err := w.seal(lk); err != nil {
					return false, err
				}
			}
		}
	}
	keys := make([]ChannelKey, len(moved))
	for i, lk := range moved {
		keys[i] = lk.ch.Key
	}
	if ok, err := w.st.HandTo(ctx, to.st, keys); err != nil || !ok {
		return ok, err
	}
	if whole {
		w.giveClock(to)
	}
	// After a part move, w keeps and logs the Seals, as it logged the records before.
	sealed := false
	for _, lk := range moved {
		if retyped(lk) {
			if err := w.seal(lk); err != nil {
				return false, err
			}
			sealed = true
		}
	}
	if sealed {
		w.signalDue()
	}
	for _, lk := range moved {
		dst, writes := to.byKey[lk.ch.Key]
		if !writes {
			dst = &logKey{ch: lk.ch, code: lk.code}
			to.extra = append(to.extra, dst)
		}
		dst.h, dst.w, dst.id, dst.committed, dst.dirty =
			lk.h, lk.w, lk.id, lk.committed, lk.dirty
		dst.rising = false
		lk.h, lk.w, lk.id, lk.committed, lk.dirty = nil, nil, 0, 0, false
	}
	w.extra = slices.DeleteFunc(w.extra, func(lk *logKey) bool {
		return slices.Contains(moved, lk)
	})
	w.readUnclaimed()
	to.readUnclaimed()
	if whole {
		return true, to.breakStretch()
	}
	return true, nil
}

// giveClock gives to the records of w, a writer of the clock, that the log does not
// hold yet, and makes to a writer of the clock. The stamps of each commit of to against
// the stored stamps are durable. When to then holds a sealed segment or a full entry,
// it sends on the channel of SyncDue of to, as a commit does.
func (w *logWriter) giveClock(to *logWriter) {
	if lk := to.clockKey; lk != nil {
		to.dropHeld(droppedAtTake)
		to.keys = slices.Insert(to.keys, 0, lk)
		to.byKey[to.clock] = lk
		to.stamps, to.clockKey = nil, nil
		to.pinned = true
	}
	to.sealed = append(to.sealed, w.sealed...)
	w.sealed = w.sealed[:0]
	if len(w.queued) == 0 && len(to.queued) == 0 {
		to.entry.Prepend(&w.entry)
	} else {
		if w.entry.Len() > 0 {
			w.queued = append(w.queued, w.entry)
			w.entry = log.Entry{}
		}
		to.queued = slices.Concat(w.queued, to.queued)
		w.queued = nil
	}
	to.logged = slices.Concat(w.logged, to.logged)
	to.against, w.against = w.against, 0
	clear(w.logged)
	w.logged = w.logged[:0]
	if to.queueFull() || len(to.sealed) > 0 || len(to.queued) > 0 {
		to.signalDue()
	}
}

// syncStored syncs w as sync does, without a wait. It returns an error that wraps
// state.ErrStampsNotDurable, and syncs nothing, while the stamps that its commits need
// are not durable.
func (w *logWriter) syncStored(ctx context.Context) error {
	err := w.st.StampsDurable(w.needStamps()...)
	if errors.Is(err, state.ErrStampsNotDurable) {
		return err
	}
	return w.syncIn(ctx, false, false)
}

// dropUnstamped drops the samples of moved, keys that w writes against the stored
// stamps of its clock, that its last commit asked to store and could not. It reports
// them to the error handler in one error.
func (w *logWriter) dropUnstamped(moved []*logKey) {
	var dropped []error
	for _, lk := range moved {
		n := lk.dropped + w.takeEarly(lk)
		for _, r := range lk.ranges {
			n += r.samples
		}
		if lk.w != nil {
			lk.w.PutBack()
		}
		lk.ranges, lk.asked, lk.dropped, lk.unplaced = lk.ranges[:0], 0, 0, 0
		dropped = w.appendDropped(dropped, lk, n, droppedAtMove)
	}
	w.samples = 0
	for _, lk := range w.keys {
		var n uint32
		for _, r := range lk.ranges {
			n += r.samples
		}
		w.samples = max(w.samples, n)
	}
	w.keepDropped(dropped)
}

// readUnclaimed reads the refusal of a write of each key of w that another writer
// claims from the state. The other writer of a key that comes back to w can have stored
// samples in the room of the stretch, so the next write reads the room again.
func (w *logWriter) readUnclaimed() {
	w.unclaimed = 0
	if w.unstored {
		return
	}
	for _, lk := range w.keys {
		held := lk.unclaimed != nil
		if lk.unclaimed = w.st.Unclaimed(lk.ch.Key); lk.unclaimed != nil {
			w.unclaimed++
		} else if held {
			w.room = telem.TimeStampMin
		}
	}
}

// skipHeld claims each key of fr that no writer claims any more, with its open segment,
// unless skip skips it. It returns the refusal of the first key that another writer
// claims and that skip does not skip, the clock included. Otherwise it keeps, for the
// rest of the write, a skip that skips each key of w that another writer claims, and
// asks skip for the others. It asks skip once for each key that w does not claim.
func (w *logWriter) skipHeld(
	ctx context.Context,
	fr Frame,
	skip func(ChannelKey) bool,
) error {
	w.in.skip = skip
	if w.unclaimed == 0 && w.clockKey == nil {
		return nil
	}
	w.wanted = w.wanted[:0]
	for i, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		if k == w.clock && w.clockKey != nil {
			if err := w.checkClockFree(fr.RawSeriesAt(i), skip); err != nil {
				return err
			}
			continue
		}
		if lk, ok := w.byKey[k]; ok && lk.unclaimed != nil &&
			(skip == nil || !skip(k)) {
			w.wanted = append(w.wanted, k)
		}
	}
	if len(w.wanted) > 0 {
		if err := w.claimFree(ctx); err != nil {
			return err
		}
	}
	if w.unclaimed > 0 {
		w.skip, w.in.skip = skip, w.skipHeldKeys
	}
	return nil
}

// checkClockFree returns the refusal of a take of the clock, with the stamps of s,
// while another writer claims the clock, unless skip skips the clock.
func (w *logWriter) checkClockFree(
	s telem.Series,
	skip func(ChannelKey) bool,
) error {
	// The check of the frame refuses a bad series.
	valid := w.clockKey.ch.ValidateSeries(s) == nil
	if w.unstored || !valid || s.Len() == 0 || (skip != nil && skip(w.clock)) {
		return nil
	}
	held, err := w.st.ClockHeld(s.ValueAt[telem.TimeStamp](0))
	return errors.Join(err, held)
}

// claimFree claims each of wanted that no other writer claims, and goes on with its
// open segment. A writer that claims its clock goes on with the stretch that the clock
// kept. It returns the refusal of the first of wanted that another writer claims.
func (w *logWriter) claimFree(ctx context.Context) error {
	claimed, err := w.st.ClaimFree(ctx, w.wanted)
	if err != nil {
		return err
	}
	w.readUnclaimed()
	keys := make([]*logKey, len(claimed))
	for i, k := range claimed {
		keys[i] = w.byKey[k]
		w.fresh = w.fresh || k == w.clock
	}
	if err = w.takeOver(keys, w.lastCommit); err != nil {
		return errors.Mark(err, errTakeOver)
	}
	w.placeAfter(keys)
	for _, k := range w.wanted {
		if err = w.byKey[k].unclaimed; err != nil {
			return err
		}
	}
	return nil
}

// errTakeOver marks the error of a takeover of the open segments of claimed keys, which
// breaks the writer.
var errTakeOver = errors.New("the takeover of an open segment failed")

// heldOrSkipped reports whether another writer claims k, or the skip of the running
// Write skips it.
func (w *logWriter) heldOrSkipped(k ChannelKey) bool {
	if lk, ok := w.byKey[k]; ok && lk.unclaimed != nil {
		return true
	}
	return w.skip != nil && w.skip(k)
}

// dropKept takes the stretch that the clock kept when w holds the clock and has not
// written, so no write goes on with it.
func (w *logWriter) dropKept() error {
	if !w.fresh || w.unstored || !w.holdsClock() {
		return nil
	}
	w.fresh = false
	_, _, err := w.st.Continue(0, 0)
	return err
}

// needStamps returns the logged Commits that need the stored stamps of the clock: each
// one of a writer that does not write its clock, and those before the clock's first
// write of a writer that took its clock.
func (w *logWriter) needStamps() []*log.Commit {
	if w.stamps != nil {
		return w.logged
	}
	return w.logged[:w.against]
}

// waitStamps returns nil once the stamps that the logged commits of w need are durable,
// and waits for them when wait is true. When they are not durable yet, it first calls
// syncClock, and an error it returns then keeps the error of syncClock. It fails at
// once for stamps that the clock took back, since no sync makes them durable. It calls
// syncClock and waits with the lock of w released, so that the writer of the clock can
// sync while it waits for w. A handoff can then take keys and records of w, so it reads
// what it needs again under the lock.
func (w *logWriter) waitStamps(ctx context.Context, wait bool) error {
	var syncErr error
	for asked := false; ; asked = true {
		needs := w.needStamps()
		if len(needs) == 0 {
			return nil
		}
		err := w.st.StampsDurable(needs...)
		if err == nil {
			return nil
		}
		hook := w.syncClock
		if asked {
			hook = nil
		}
		if !errors.Is(err, state.ErrStampsNotDurable) || (hook == nil && !wait) {
			return errors.Join(err, syncErr)
		}
		// Another writer can fill the commits again once the lock is released.
		commits := make([]*log.Commit, len(needs))
		for i, c := range needs {
			commits[i] = &log.Commit{
				Alignment: c.Alignment,
				Samples:   c.Samples,
				First:     c.First,
				Last:      c.Last,
			}
		}
		err = nil
		w.lock.release(func() {
			if hook != nil {
				syncErr = hook(ctx)
			}
			if wait {
				err = w.parkForStamps(ctx, func(ctx context.Context) error {
					return w.st.WaitStamps(ctx, commits...)
				})
			}
		})
		if err != nil {
			return errors.Join(err, syncErr)
		}
	}
}

// parkForStamps waits with wait until the stamps that it waits for are durable, or
// until the engine starts to close.
func (w *logWriter) parkForStamps(
	ctx context.Context,
	wait func(context.Context) error,
) error {
	waitCtx, release := w.e.appends.bind(ctx)
	defer release()
	err := wait(waitCtx)
	if err != nil && w.e.appends.closingStarted() {
		return errors.Join(err, ErrDBClosed)
	}
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return errors.Mark(err, errWaitEnded)
	}
	return err
}

// errWaitEnded marks the error of a wait for stamps that the end of its ctx ended.
var errWaitEnded = errors.New("the wait for stamps ended")

// waitEnded reports whether err is the end of a sync's wait for stamps at the end of
// its ctx. The commits of the sync then stay visible, and a later sync makes them
// durable. The end of ctx in any other wait is not such an end.
func waitEnded(err error) bool { return errors.Is(err, errWaitEnded) }

// sync syncs every segment that is new or dirty, then logs the records since the last
// sync, oldest entry first, and waits until they are durable. It first waits until the
// stamps of the commits against the stored stamps of the clock are durable, so the log
// never holds its data before the stamps. When ctx ends first, sync returns its error,
// and the commits stay visible for the next sync. The file and log syncs run with the
// lock of w released, so a Write or Commit of w runs beside them, and one sync of w
// runs at a time. A failed segment sync, an entry that the log refuses, or a clock that
// takes the stamps back, takes the samples that no durable record covers out of view,
// also those of a segment whose Seal is not durable and those committed during the
// sync, reports their time ranges to history, and also to the error handler after a
// failed file or log sync, and logs the Seal of each segment at its durable length. A
// full log refuses those Seals too, and the state then holds them. Once the engine
// starts to close, sync returns ErrDBClosed and syncs nothing. A sync in progress then
// ends its wait for stamps with ErrDBClosed, and takes back the commits that the stamps
// were for.
func (w *logWriter) sync(ctx context.Context) error { return w.syncIn(ctx, true, true) }

// syncIn syncs as syncWith does, once it enters the append gate, so the close of the
// engine waits for it. Once the engine starts to close, it syncs nothing and returns
// ErrDBClosed.
func (w *logWriter) syncIn(ctx context.Context, wait, release bool) error {
	if !w.e.appends.enter() {
		return ErrDBClosed
	}
	defer w.e.appends.exit()
	return w.syncWith(ctx, wait, release)
}

// syncWith syncs as sync does. When wait is false, it does not wait for those stamps:
// when they are still not durable after syncClock, it takes back the commits that no
// sync made durable. When release is false, it keeps the lock of w through the syncs,
// for a caller that cannot let other calls of w run. The first sync that succeeds after
// a switch to the clock releases the pin of the clock.
func (w *logWriter) syncWith(ctx context.Context, wait, release bool) error {
	taken := w.takeBacks
	err := w.awaitStamps(ctx, wait)
	if w.takeBacks != taken {
		return w.takeBackErr
	}
	if waitEnded(err) {
		return err
	}
	if err != nil {
		err = w.takeBackAll(ctx, err, false)
		for _, s := range w.sealed {
			err = errors.Join(err, s.h.Close())
		}
		w.sealed = w.sealed[:0]
		return err
	}
	f := w.begin()
	if release {
		w.lock.release(func() { f.fly(w.e) })
	} else {
		f.fly(w.e)
	}
	return w.land(ctx, f)
}

// awaitStamps waits until no sync of w is in progress, then for the stamps of its
// commits as waitStamps does. Both waits release the lock of w, so it waits again when
// another sync started meanwhile. It returns once a take back of w runs meanwhile, and
// then does not wait for the stamps.
func (w *logWriter) awaitStamps(ctx context.Context, wait bool) error {
	taken := w.takeBacks
	for {
		if w.awaitFlight(); w.takeBacks != taken {
			return nil
		}
		// The wait comes first, since a handoff can change the keys and records of w in
		// it.
		err := w.waitStamps(ctx, wait)
		if w.flight == nil || w.takeBacks != taken {
			return err
		}
	}
}

// awaitFlight waits with the lock of w released until no sync of w is in progress.
func (w *logWriter) awaitFlight() {
	for w.flight != nil {
		f := w.flight
		w.lock.release(func() { <-f.done })
	}
}

// flight is a sync of a logWriter. It owns what the sync makes durable, so its file and
// log syncs need no lock of the writer.
type flight struct {
	// entries holds the entries to log, oldest first, and logged their Commits.
	entries []log.Entry
	logged  []*log.Commit
	// handles holds the files to sync, and sealed the files of the sealed segments,
	// which the land closes.
	handles, sealed []keyedHandle
	pinned          bool
	// syncErr is the error of the segment syncs and logErr that of the log.
	syncErr, logErr error
	// done closes once the flight lands.
	done chan struct{}
}

// begin starts a flight with every record that w has not logged and every file that it
// has not synced, and leaves w with none of them.
func (w *logWriter) begin() *flight {
	f := &flight{
		entries: append(w.queued, w.entry),
		logged:  w.logged,
		sealed:  w.sealed,
		pinned:  w.pinned,
		done:    make(chan struct{}),
	}
	w.queued, w.entry, w.spare = nil, w.spare, log.Entry{}
	w.logged, w.sealed, w.pinned, w.against = nil, nil, false, 0
	f.handles = slices.Clone(f.sealed)
	for lk := range w.claimed() {
		if lk.dirty && lk.h != nil {
			f.handles = append(f.handles, keyedHandle{key: lk.ch.Key, h: lk.h})
			lk.dirty = false
		}
	}
	w.flight = f
	return f
}

// fly syncs the files of f, then logs its entries in order and waits for each. It stops
// at the first error, so the log holds no entry after one that it refused.
func (f *flight) fly(e *engine) {
	if f.syncErr = syncHandles(e, f.handles); f.syncErr != nil {
		return
	}
	for i := range f.entries {
		if f.entries[i].Len() == 0 {
			continue
		}
		ack := e.log.Append(&f.entries[i])
		if _, f.logErr = ack.Wait(); f.logErr != nil {
			return
		}
	}
}

// land ends f. After a failure, it takes back the samples that no durable record
// covers, as sync does. It closes the files of the sealed segments of f.
func (w *logWriter) land(ctx context.Context, f *flight) (err error) {
	defer close(f.done)
	w.flight = nil
	// The log no longer reads the records of f once it answered, nor after an error.
	w.spent = append(w.spent, f.logged...)
	last := &f.entries[len(f.entries)-1]
	last.Reset()
	w.spare = *last
	if f.syncErr != nil || f.logErr != nil {
		w.pinned = w.pinned || f.pinned
	}
	switch {
	case f.syncErr != nil:
		for lk := range w.claimed() {
			if lk.h != nil && slices.ContainsFunc(f.handles, func(s keyedHandle) bool {
				return s.h == lk.h
			}) {
				lk.dirty = true
			}
		}
		err = w.takeBackAll(ctx, f.syncErr, true)
	case errors.Is(f.logErr, log.ErrSyncFailed):
		// The log may hold the entry, so the records since stay out of it.
		w.resetEntry()
		taken, takeErr := w.st.TakeBackUnknown()
		w.reportTaken(ctx, taken, f.logErr, true)
		err = errors.Join(markTaken(f.logErr, taken, true), takeErr)
		w.takeBacks, w.takeBackErr = w.takeBacks+1, err
	case f.logErr != nil:
		// The log took none of the entries from the refused one on.
		err = w.takeBackAll(ctx, f.logErr, true)
	case f.pinned:
		err = w.st.Unpin()
	}
	for _, s := range f.sealed {
		err = errors.Join(err, s.h.Close())
	}
	return err
}

// syncHandles syncs the segment files of hs and names the channel of each that fails.
func syncHandles(e *engine, hs []keyedHandle) error {
	files := make([]*segment.Handle, len(hs))
	for i, s := range hs {
		files[i] = s.h
	}
	errs := e.budget.SyncEach(files)
	for i, err := range errs {
		errs[i] = channel.Wrap(hs[i].key, err)
	}
	return errors.Join(errs...)
}

// takeBackAll drops every record that w has not logged, takes back the samples that no
// durable record covers, and logs the Seals of their segments. It reports the samples
// that it took as caused by cause, to the error handler too when lost is true, and
// returns cause, marked as markTaken marks it, with the errors of the take back.
func (w *logWriter) takeBackAll(ctx context.Context, cause error, lost bool) error {
	w.resetEntry()
	seals, taken, err := w.st.TakeBack()
	w.reportTaken(ctx, taken, cause, lost)
	for i := range seals {
		w.entry.Add(&seals[i])
	}
	err = errors.Join(markTaken(cause, taken, lost), err, w.flush())
	w.takeBacks, w.takeBackErr = w.takeBacks+1, err
	return err
}

// markTaken marks cause with ErrSamplesTakenBack when lost is true and a take back took
// committed samples out of view, so a caller can tell the loss apart from a commit
// refusal that a Close joins to it.
func markTaken(cause error, taken []state.Taken, lost bool) error {
	if !lost || len(taken) == 0 {
		return cause
	}
	return errors.Mark(cause, ErrSamplesTakenBack)
}

// reportTaken reports to history each time range that a take back took out of view.
// When lost is true, a failed file or log sync lost the samples, which readers may have
// seen, so it also reports them to the error handler in one error, with an error of
// each key that wraps cause and is marked with ErrSamplesTakenBack.
func (w *logWriter) reportTaken(
	ctx context.Context,
	taken []state.Taken,
	cause error,
	lost bool,
) {
	for _, t := range taken {
		w.history(ctx, HistoryChange{Key: t.Key, TimeRange: t.TimeRange})
	}
	if !lost || len(taken) == 0 {
		return
	}
	errs := make([]error, len(taken))
	for i, t := range taken {
		errs[i] = channel.Wrap(t.Key, errors.Mark(errors.Wrapf(
			cause,
			"took back the samples from %s to %s",
			t.TimeRange.Start,
			t.TimeRange.End,
		), ErrSamplesTakenBack))
	}
	w.e.errorHandler(errors.Join(errs...))
}

// flush logs the entry and waits until it is durable. The state holds the Seals of an
// entry that the log refuses.
func (w *logWriter) flush() error {
	if w.entry.Len() == 0 {
		return nil
	}
	ack := w.e.log.Append(&w.entry)
	w.resetEntry()
	_, err := ack.Wait()
	return err
}

// close seals each held segment that a delete emptied, syncs, releases the claims of w,
// and closes its segment files. An unstored writer holds none of them. Once the engine
// starts to close, close only closes the files, and returns ErrDBClosed. After a sync
// with every sample committed, the clock keeps the stretch of w for the next session. A
// writer that is not broken and does not write its clock first commits the samples that
// its last commit asked to store. It reports its history changes on ctx.
func (w *logWriter) close(ctx context.Context, broken bool) error {
	if !w.e.appends.enter() {
		return errors.Join(ErrDBClosed, w.closeFiles())
	}
	defer w.e.appends.exit()
	if w.unstored {
		return nil
	}
	err := w.failed
	if err == nil && !broken && w.stamps != nil {
		err = w.commitAsked(ctx)
	}
	err = errors.Join(err, w.sealEmpty())
	err = errors.Join(err, w.syncWith(ctx, false, false))
	// A writer that does not write its clock has no stretch to keep.
	var kept state.Stretch
	if err == nil && w.samples == 0 && w.stamps == nil {
		kept = state.Stretch{Number: w.number, Next: w.next, Last: w.last, Step: w.step}
	}
	err = errors.Join(err, w.st.CloseKeeping(kept), w.closeFiles())
	// A Delete of a key that w claims waits for this close.
	w.e.askDelete()
	return errors.Join(err, errors.Join(w.lost...))
}

// commitAsked commits the samples of each key that its last commit asked to store, as
// far as the clock stamps them, for a writer that does not write its clock. It then
// drops every other sample, and reports the asked samples that it drops.
func (w *logWriter) commitAsked(ctx context.Context) error {
	if err := w.placeEarly(ctx); err != nil {
		return err
	}
	asks := false
	for _, lk := range w.keys {
		lk.ranges = lk.ranges[:lk.asked]
		asks = asks || len(lk.ranges) > 0
	}
	var err error
	if asks {
		_, _, err = w.commit(ctx, nil)
	}
	w.dropHeld(droppedAtClose)
	return err
}

// dropFinal drops the held samples of each key of batch, for a stored writer that does
// not write its clock, once none of them can store, as its Close would, so they take no
// room until then. It counts them for the report at Close. A key that skip held keeps
// its samples for its next commit, since some of them can lie on stamps.
func (w *logWriter) dropFinal() {
	for _, lk := range w.batch {
		if lk.w != nil {
			lk.w.PutBack()
		}
		for _, r := range lk.ranges[:lk.asked] {
			lk.dropped += r.samples
		}
		lk.ranges, lk.asked = lk.ranges[:0], 0
	}
}

// ask records that a commit of the caller asks to store the samples of each key that
// skip does not hold, which counts the samples that w wrote before its first sample had
// a place.
func (w *logWriter) ask(skip func(ChannelKey) bool) {
	if w.stamps == nil {
		return
	}
	for _, lk := range w.keys {
		if skip == nil || !skip(lk.ch.Key) {
			lk.unplaced = w.stamps.unplaced
		}
	}
}

// askedSamples returns the samples of lk that commits asked to store and that no commit
// stored: those that a drop took out, those that lk holds, and, for a key that w wrote,
// those that w wrote before its first sample had a place.
func (w *logWriter) askedSamples(lk *logKey) uint32 {
	n := lk.dropped
	for _, r := range lk.ranges[:lk.asked] {
		n += r.samples
	}
	if lk.frame > 0 {
		n += lk.unplaced
	}
	return n
}

// dropHeld drops the samples that a writer that does not write its clock holds, and
// keeps an ErrSamplesDropped for the samples that a commit asked to store, for Close to
// return.
func (w *logWriter) dropHeld(when string) {
	var dropped []error
	for _, lk := range w.keys {
		dropped = w.appendDropped(dropped, lk, w.askedSamples(lk), when)
		lk.dropped, lk.unplaced = 0, 0
	}
	w.putBack()
	w.stamps.unplaced = 0
	w.keepDropped(dropped)
}

// Each drop says what the caller must do with the channel that times the samples before
// the event that dropped them.
const (
	droppedAtClose = "write and commit its samples before you close this writer"
	droppedAtMove  = "write and commit its samples before the other channel moves to " +
		"another writer"
	droppedAtTake = "write and commit its samples before this writer writes it"
)

// appendDropped appends to dropped an ErrSamplesDropped for the n samples of lk that a
// commit asked to store, when n is not zero. w does not write its clock. when is one of
// the dropped constants.
func (w *logWriter) appendDropped(
	dropped []error,
	lk *logKey,
	n uint32,
	when string,
) []error {
	if n == 0 {
		return dropped
	}
	return append(dropped, newUnstamped(
		lk.ch.Key,
		w.stamps.walked(),
		"dropped samples with no timestamps",
		n,
		when,
	))
}

// keepDropped keeps the errors of dropped, one for each key, for Close to return.
func (w *logWriter) keepDropped(dropped []error) {
	w.lost = append(w.lost, dropped...)
}

// sealEmpty seals each open segment that w holds and a delete emptied, so its file goes
// once the Seal is durable: no switch comes to seal it on a full disk.
func (w *logWriter) sealEmpty() error {
	seals, err := w.st.SealEmpty()
	if err != nil {
		return err
	}
	for i := range seals {
		w.entry.Add(&seals[i])
		for lk := range w.claimed() {
			if lk.h != nil && lk.id == seals[i].Segment {
				w.sealed = append(w.sealed, keyedHandle{key: lk.ch.Key, h: lk.h})
				lk.h, lk.w = nil, nil
			}
		}
	}
	return nil
}

// closeFiles closes the segment files of w.
func (w *logWriter) closeFiles() error {
	var err error
	for _, s := range w.sealed {
		err = errors.Join(err, s.h.Close())
	}
	w.sealed = w.sealed[:0]
	for lk := range w.claimed() {
		if lk.h != nil {
			err = errors.Join(err, lk.h.Close())
		}
	}
	return err
}

// maxListedDataChannels is the most data channels that the error for a missing clock
// lists.
const maxListedDataChannels = 8

// oneSeriesPerChannelError returns the error for a second series of the channel or the
// time of key, as of says.
func oneSeriesPerChannelError(key ChannelKey, of string) error {
	return channel.Wrap(key, errors.Wrapf(
		validate.ErrValidation,
		"frame must have exactly one series per channel, found more than one for "+
			"the %s",
		of,
	))
}

// sameLengthForAllSeriesError returns the error for a series of the channel or the time
// of key, as of says, that does not have lengthOfFrame samples.
func sameLengthForAllSeriesError(
	key ChannelKey,
	of string,
	lengthOfFrame int64,
	series telem.Series,
) error {
	return channel.Wrap(key, errors.Wrapf(
		validate.ErrValidation,
		"frame must have the same length for all series. The rest of the series in "+
			"the frame have length %d, while the series for the %s has length %d. "+
			"See https://docs.synnaxlabs.com/reference/client/write-data#rule-1",
		lengthOfFrame,
		of,
		series.Len(),
	))
}

// missingChannelError returns the error for a frame of the group of clock, whose data
// channels are data, with no series for missing. It sorts data.
func missingChannelError(clock, missing ChannelKey, data []ChannelKey) error {
	if clock != missing {
		return channel.Wrap(missing, errors.Wrap(
			validate.ErrValidation,
			"frame has no series for the channel, but has one for a channel that "+
				"shares its timestamps",
		))
	}
	slices.Sort(data)
	shown := min(len(data), maxListedDataChannels)
	needs := make([]error, 0, shown+2)
	needs = append(needs, validate.ErrValidation)
	for _, k := range data[:shown] {
		needs = append(needs, channel.Wrap(k, errors.New("needs timestamps")))
	}
	if hidden := len(data) - shown; hidden > 0 {
		needs = append(needs, errors.Newf("and %d more", hidden))
	}
	return channel.Wrap(clock, errors.Wrap(
		errors.Join(needs...),
		"received no timestamps, which each frame must hold with its data channels",
	))
}
