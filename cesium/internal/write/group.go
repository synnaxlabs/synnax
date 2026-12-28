// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package write writes frames to the segments of their channels and commits them to the
// log.
package write

import (
	"cmp"
	"context"
	"iter"
	"math"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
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
	e  *store.Engine
	st *state.Writer
	// history reports the time range of a commit before the newest data of a key, and
	// of the samples that a take back takes out of view.
	history func(context.Context, store.HistoryChange)
	// clock is the key of the clock, and keys holds the clock first when the writer
	// writes it.
	clock channel.Key
	keys  []*logKey
	byKey map[channel.Key]*logKey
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
	skip func(channel.Key) bool
	// in is the part of the frame of the running Write that w checked.
	in logFrame
	// skipHeldKeys is heldOrSkipped, bound at open so that a Write allocates nothing
	// for it.
	skipHeldKeys func(channel.Key) bool
	// stamps finds the stored stamps of the samples of a writer that does not write its
	// clock, and is nil for a writer that does. plan is the placement of its checked
	// frame.
	stamps *placer
	plan   stampPlan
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
	wanted []channel.Key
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
	// extra holds the keys that a pause moved to another group, with the open segments
	// that they left in w, which w syncs and closes.
	extra []*logKey
	// whole and cuts hold the series of the frame in writeData and the byte offset that
	// each has written, or -1 for a series that it skips.
	whole []telem.Series
	cuts  []int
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
	// fresh is true until the first stretch of the session. That stretch may go on with
	// the stretch that the clock kept only when started is true.
	fresh bool
	// started is true for a session that opened with a start. One with no start leaves
	// the time before its first write free for samples that come late, such as those
	// that a Driver stored while it had no Core.
	started bool
	// The uncommitted range: the index of its first sample, its first and last stamps,
	// and its sample count.
	from       uint32
	first, end telem.TimeStamp
	samples    uint32
	// lastCommit is the end of the last commit, or the start of the writer.
	lastCommit telem.TimeStamp
	// joined is true from the first stored sample of a stretch to the end of the
	// stretch. Until then, no next sample needs an earlier keyframe.
	joined bool
	// reclaimable is true when an open segment of w may have enough dead bytes to end
	// early. The owner of the state sets it after a delete.
	reclaimable atomic.Bool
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
	excluded []channel.Key
	sealed   []keyedHandle
	// batch holds the keys of the commit in progress, withheld the keys with samples
	// that skip or a split keeps out of it, records its records, and commits the copies
	// of the records that the state commits and the entry logs.
	batch    []*logKey
	withheld []channel.Key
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
	skip func(channel.Key) bool
	// n is the number of samples of each series, or zero with no series to write.
	n int64
	// first and last are the stamps at the ends of the clock series, and step is the
	// smallest time between two of its stamps, or zero for one stamp.
	first, last telem.TimeStamp
	step        telem.TimeSpan
	// times is the series of the clock, or of the times of a writer with a source, that
	// the frame holds.
	times telem.Series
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
	// ends is true when a delete left the open segment with enough dead bytes for a
	// rewrite. The segment then ends at the next commit, or at the next keyframe.
	ends bool
	// frame is the last frame that held a series of the key.
	frame int
	// ranges holds the uncommitted samples of the key, oldest first. Only the last one
	// can be open. When split is not zero, the ones from it on go to the next segment.
	ranges []keyRange
	split  int
}

// keyRange is a range of uncommitted samples of one key with consecutive alignments.
type keyRange struct {
	// frame is the write that started the range, which orders the commit records.
	frame       int
	alignment   telem.Alignment
	samples     uint32
	first, last telem.TimeStamp
	// slot is the end of the range in the segment of the key, once closed.
	slot   log.Slot
	closed bool
}

// openLogWriters opens a log writer for each group of cfg on the pointer log layout, or
// for its clock and channels when it has no group. It reads the channels of every group
// before it opens the first, and closes each writer that it opened when a later one
// fails. Before it picks a clock, it checks that every group can open, so an open that
// it refuses there takes no clock key.
func (ws *Writers) openLogWriters(
	ctx context.Context,
	cfg WriterConfig,
) ([]*logWriter, error) {
	groups := cfg.Groups
	if len(groups) == 0 {
		groups = []Group{{Keys: cfg.Channels, SyncClock: cfg.SyncClock}}
	}
	start, idle := cfg.Start, cfg.Start.IsZero()
	if idle {
		start = telem.NewTimeStamp(ws.E.Clock.Now())
	}
	if !cfg.Unstored {
		if err := ws.E.WriteError(); err != nil {
			return nil, err
		}
	}
	picks := false
	opens := make([]logGroup, len(groups))
	writers := make([]*logWriter, len(groups))
	lock, due := new(writerLock), make(chan struct{}, 1)
	clocks := sync.OnceValues(func() (set.Set[channel.Key], error) {
		return clocksOfOthers(ws.E, groups)
	})
	named := cfg.Clock
	for i, g := range groups {
		cfg = groupConfig(cfg, named, g)
		var err error
		if cfg.Clock, err = groupClock(ws.E, cfg, g.TimeOf, start, i); err != nil {
			return nil, err
		}
		if opens[i], err = ws.newLogGroup(cfg, i, g.TimeOf, clocks); err != nil {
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
			if err := checkGroups(ctx, ws.E, opens); err != nil {
				return nil, err
			}
		}
		if err := ws.pickClocks(ctx, opens); err != nil {
			return nil, err
		}
	}
	if cfg.Unstored {
		return writers, nil
	}
	if err := ws.openGroups(ctx, opens, writers); err != nil {
		return nil, err
	}
	return writers, nil
}

// groupConfig returns cfg with the clock and the channels of g, and the type of that
// clock. The clock is named when g has none.
func groupConfig(cfg WriterConfig, named channel.Key, g Group) WriterConfig {
	if g.Clock == 0 {
		cfg.Clock, cfg.Channels = named, lo.Uniq(g.Keys)
		return cfg
	}
	cfg.Clock = g.Clock
	cfg.Channels = lo.Uniq(append([]channel.Key{g.Clock}, g.Keys...))
	cfg.Types = lo.Assign(
		cfg.Types,
		map[channel.Key]telem.DataType{g.Clock: telem.TimestampT},
	)
	return cfg
}

// groupClock checks the start of cfg, the config of the group at index i of an open,
// and returns its clock: that of its source, the channel timeOf, from start, when it
// has one. A writer whose open picks its clock writes the stamps of that clock.
func groupClock(
	e *store.Engine,
	cfg WriterConfig,
	timeOf channel.Key,
	start telem.TimeStamp,
	i int,
) (channel.Key, error) {
	if cfg.Clock != 0 {
		if err := checkStart(cfg); err != nil {
			return 0, err
		}
	}
	if timeOf != 0 {
		return timeOfClock(e, timeOf, start, i)
	}
	return cfg.Clock, nil
}

// openGroups opens the writers of opens in order, and closes each writer that it
// opened when a later one fails.
func (ws *Writers) openGroups(
	ctx context.Context,
	opens []logGroup,
	writers []*logWriter,
) error {
	for i := range opens {
		err := ws.openGroup(ctx, opens, i)
		if err == nil {
			continue
		}
		for _, opened := range slices.Backward(writers[:i]) {
			err = errors.Join(err, opened.close(context.WithoutCancel(ctx)))
		}
		return err
	}
	return nil
}

// namedClock returns the clock channel that cfg names, and an error when it is not of
// type timestamp or holds samples that another clock times.
func namedClock(e *store.Engine, cfg WriterConfig) (channel.Channel, error) {
	clock := channel.Channel{
		Key:      cfg.Clock,
		DataType: cfg.Types[cfg.Clock],
		IsIndex:  true,
		Index:    cfg.Clock,
	}
	if clock.DataType != telem.TimestampT {
		return channel.Channel{}, channel.Wrap(cfg.Clock, errors.Wrap(
			validate.ErrValidation,
			"writer clock must be of type timestamp",
		))
	}
	data, err := timedByOther(e, cfg.Clock)
	data, err = partFault(e, data, err)
	if err != nil {
		return channel.Channel{}, err
	}
	if data {
		return channel.Channel{}, channel.Wrap(cfg.Clock, errors.Wrap(
			validate.ErrValidation,
			"writer clock has samples that another clock times",
		))
	}
	return clock, nil
}

// newLogGroup returns the group at index i of an open, whose writer writes the clock
// and the channels of cfg and is not open yet, against the samples of source when it is
// not zero. clocks gives clocksOfOthers of the open. The config of its state writer has
// no start. It holds the lock of the keys only while it reads the channels of cfg,
// since the open of the state writer can wait.
func (ws *Writers) newLogGroup(
	cfg WriterConfig,
	i int,
	source channel.Key,
	clocks func() (set.Set[channel.Key], error),
) (logGroup, error) {
	w := &logWriter{
		e:          ws.E,
		clock:      cfg.Clock,
		history:    ws.History,
		byKey:      make(map[channel.Key]*logKey, len(cfg.Channels)),
		unstored:   cfg.Unstored,
		streamed:   cfg.Streamed,
		skipsLate:  cfg.SkipsLate,
		lastCommit: cfg.Start,
		start:      cfg.Start,
		fresh:      true,
		started:    !cfg.Start.IsZero(),
	}
	w.skipHeldKeys = w.heldOrSkipped
	stateCfg, err := readLogChannels(ws.E, w, cfg, i, source, clocks)
	if err != nil {
		return logGroup{}, err
	}
	return logGroup{w: w, cfg: stateCfg}, nil
}

// readLogChannels checks each key of cfg, the group at index i of an open, against the
// types of cfg and the segments of the key, puts the keys into w, and returns the
// config of its state writer with no start. The clock of a group with a source has no
// type to read. It returns ErrDBClosed when the DB is closed.
func readLogChannels(
	e *store.Engine,
	w *logWriter,
	cfg WriterConfig,
	i int,
	source channel.Key,
	clocks func() (set.Set[channel.Key], error),
) (state.WriterConfig, error) {
	picked, timed := cfg.Clock == 0, source != 0
	if err := checkWriterKeys(e, cfg, picked || timed); err != nil {
		return state.WriterConfig{}, err
	}
	var clock channel.Channel
	if !picked && !timed {
		var err error
		if clock, err = namedClock(e, cfg); err != nil {
			return state.WriterConfig{}, err
		}
	}
	keys := make([]state.WriterKey, 0, len(cfg.Channels))
	for _, key := range cfg.Channels {
		ch := channel.Channel{Key: key, DataType: cfg.Types[key], Index: cfg.Clock}
		// The clock of a group with a source is that of the source, which the group
		// does not write.
		if key == cfg.Clock && !timed {
			ch.IsIndex = true
		} else if err := checkDataKey(e, key, cfg.Clock, i, timed, clocks); err != nil {
			return state.WriterConfig{}, err
		}
		lk := &logKey{
			ch:     ch,
			code:   telem.CodeOf(ch.DataType),
			newDir: !e.State.HasSegments(key),
		}
		w.byKey[key] = lk
		w.keys = append(w.keys, lk)
		keys = append(keys, state.WriterKey{Key: key, DataType: uint8(lk.code)})
	}
	if _, ok := w.byKey[w.clock]; !ok && !picked {
		w.placeOnClock(clock, cfg.Start, source)
	}
	slices.SortStableFunc(w.keys, func(a, b *logKey) int {
		return boolOrder(b.ch.Key == w.clock) - boolOrder(a.ch.Key == w.clock)
	})
	return state.WriterConfig{
		Keys:       keys,
		Clock:      w.clock,
		Bounded:    cfg.Bounded,
		Inheriting: cfg.Inheriting,
		Drops:      e.State.Drops(),
		Holder:     cfg.Holder,
	}, nil
}

// checkDataKey checks that the group at index i of an open can write key as data on
// clock, which is zero when the open picks it. timed is true when the group has a
// source. clocks gives clocksOfOthers of the open.
func checkDataKey(
	e *store.Engine,
	key, clock channel.Key,
	i int,
	timed bool,
	clocks func() (set.Set[channel.Key], error),
) error {
	picked := clock == 0
	known, own, err := newestStamps(e, key)
	moved := known && !own && err == nil
	own, err = partFault(e, own, err)
	if err != nil {
		return err
	}
	// A recorded channel counts as a clock until its newest samples are data on another
	// one. In a group on a clock that the open did not pick, it always does, since that
	// clock can be the channel itself.
	own = own || ((!moved || !picked) && e.Keys.AnyRecorded(key))
	if !own {
		return nil
	}
	if !picked && !timed {
		return channel.Wrap(key, errors.Wrapf(
			validate.ErrValidation,
			"channel is not timed by the writer clock <%d>",
			clock,
		))
	}
	others, err := clocks()
	if err != nil {
		return err
	}
	if others.Contains(key) {
		return validate.PathedError(
			channel.Wrap(key, errors.Wrap(
				validate.ErrValidation,
				"the channel holds the stored times of another channel of the open",
			)),
			"groups", strconv.Itoa(i), "keys",
		)
	}
	// The new samples of the key are data on the clock of the group. Its older segments
	// keep their own stamps.
	return nil
}

// placeOnClock makes w place its samples from start on its clock, which is not one of
// its keys: clock, or that of the channel source when it is not zero.
func (w *logWriter) placeOnClock(
	clock channel.Channel,
	start telem.TimeStamp,
	source channel.Key,
) {
	w.stamps = &placer{
		e:      w.e,
		clock:  w.clock,
		start:  start,
		last:   start - 1,
		source: source,
	}
	if source != 0 {
		w.stamps.times = &logKey{ch: channel.Channel{
			Key:      w.clock,
			DataType: telem.TimestampT,
			IsIndex:  true,
		}}
		return
	}
	w.clockKey = &logKey{
		ch:     clock,
		code:   telem.CodeOf(clock.DataType),
		newDir: !w.e.State.HasSegments(w.clock),
	}
}

// checkWriterKeys checks under the lock of the keys that cfg gives a type for each of
// its keys, and for its clock unless noClock, and that no key is in a delete or in a
// directory that Open skipped. It returns ErrDBClosed when the DB is closed.
func checkWriterKeys(e *store.Engine, cfg WriterConfig, noClock bool) error {
	e.Keys.RLock()
	defer e.Keys.RUnlock()
	if e.Keys.Closed.Load() {
		return store.ErrDBClosed
	}
	check := func(key channel.Key) error {
		if _, ok := cfg.Types[key]; !ok {
			return validate.PathedError(channel.Wrap(key, errors.Wrap(
				validate.ErrValidation,
				"the writer gives no data type for the channel",
			)), "types")
		}
		if err := e.Usable(key); err != nil {
			return err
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

// timedByOther reports whether key holds segments and none of them hold the stamps of
// key itself, so that key is a channel that another clock times.
func timedByOther(e *store.Engine, key channel.Key) (bool, error) {
	known, own, err := newestStamps(e, key)
	return known && !own, err
}

// clocksOfOthers returns the keys of groups that a live record of another key names as
// its clock, among the keys of groups and their sources. A part that it cannot read
// gives none, and goes to the error handler.
func clocksOfOthers(e *store.Engine, groups []Group) (set.Set[channel.Key], error) {
	written := set.New[channel.Key]()
	keys := make([]channel.Key, 0, len(groups))
	for _, g := range groups {
		written.Add(g.Keys...)
		keys = append(append(keys, g.Keys...), g.TimeOf)
	}
	keys = lo.Uniq(keys)
	count := e.Register()
	defer e.Unregister(count)
	chs := make([]*state.Channel, len(keys))
	e.State.Load(keys, chs)
	others := set.New[channel.Key]()
	for i, ch := range chs {
		if ch == nil {
			continue
		}
		named := func(clock channel.Key) bool {
			return clock != keys[i] && written.Contains(clock)
		}
		var parted []channel.Key
		if ch.Oldest != 0 {
			var err error
			// A large part gives the clocks of all its keys, so only the records of
			// this key can confirm one.
			parted, err = read.PartClocks(e, ch)
			if err == nil && slices.ContainsFunc(parted, named) {
				parted, err = read.PartClocks(e, ch, telem.TimeRangeMax)
			}
			if _, err = partFault(e, false, err); err != nil {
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
func partFault(e *store.Engine, found bool, err error) (bool, error) {
	if _, ok := errors.AsType[checkpoint.PartError](err); ok {
		e.ErrorHandler(err)
		return false, nil
	}
	return found, err
}

// openState opens the state writer of w on cfg, and takes over the open segments of its
// keys that the state hands over.
func (w *logWriter) openState(ctx context.Context, cfg state.WriterConfig) error {
	w.idle = cfg.Idle
	cfg.OnReclaimable = func() {
		w.reclaimable.Store(true)
		w.signalDue()
	}
	st, err := w.e.State.OpenWriter(ctx, cfg)
	if err != nil {
		return err
	}
	w.st = st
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
	var checks store.Tails
	var seals []takeoverSeal
	defer func() { checks.ReportHeld(w.e, takeoverErrors(seals)) }()
	for _, lk := range keys {
		seg, held, err := w.st.Held(lk.ch.Key)
		if err != nil {
			return err
		}
		if !held {
			continue
		}
		pending := takeoverSeal{key: lk.ch.Key, id: seg.ID}
		if !sealBounds(w.e, lk.ch.DataType).Reached(seg, start) {
			failed, err := w.resume(rd, &checks, lk, seg)
			if err == nil {
				// The segment can hold dead bytes from before w held it.
				w.reclaimable.Store(true)
				continue
			}
			checks.NotResumed(seg)
			pending.failed, pending.err = failed, err
		}
		seals = append(seals, pending)
	}
	if err := w.e.RepairHeld(
		w.st,
		telem.TimeRange{Start: w.start, End: w.lastCommit},
		&checks,
	); err != nil {
		return err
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

// takeoverSeal is an open segment that a takeover seals.
type takeoverSeal struct {
	key channel.Key
	id  uint64
	// failed is what failed and err its cause, when the writer could not resume the
	// segment.
	failed string
	err    error
	sealed bool
}

// takeoverErrors returns an error for each of seals that the writer could not resume.
func takeoverErrors(seals []takeoverSeal) []error {
	var errs []error
	for _, s := range seals {
		if s.err == nil {
			continue
		}
		action := "cannot resume"
		if s.sealed {
			action = "sealed"
		}
		errs = append(errs, errors.Wrapf(s.err,
			"%s segment %d of channel %d, whose %s", action, s.id, s.key, s.failed))
	}
	return errs
}

// resume leaves the file held only when the writer can append to it. With an error, it
// also returns what failed.
func (w *logWriter) resume(
	rd *segment.Reader,
	checks *store.Tails,
	lk *logKey,
	seg state.Segment,
) (failed string, err error) {
	key := lk.ch.Key
	h, err := w.e.Files.Reopen(key, seg.ID)
	if err != nil {
		return "file cannot be opened", err
	}
	var sw *segment.Writer
	if seg.Length == 0 {
		failed = "writer cannot start"
		sw, err = segment.NewWriter(h, w.segmentConfig(lk, seg.ID))
	} else {
		c := w.e.Files.Committed(key, seg)
		var (
			from  int64
			short bool
		)
		if from, short, err = w.e.InspectTail(rd, h, c); short {
			checks.Add(seg, from)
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
		DB:       w.e.Files.DB,
		ID:       id,
		DataType: uint8(lk.code),
		Clock:    w.clock,
		Version:  segment.VersionOf(uint8(lk.code)),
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
func (w *logWriter) check(fr channel.Frame) error {
	w.excluded = w.excluded[:0]
	w.frames++
	in := logFrame{skip: w.in.skip}
	clock, n, err := w.validate(fr)
	if err != nil {
		return err
	}
	in.n, in.times = n, clock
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
func (w *logWriter) write(
	ctx context.Context,
	fr channel.Frame,
) (channel.Frame, bool, error) {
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
func (w *logWriter) writeKeys(
	ctx context.Context,
	fr channel.Frame,
) (channel.Frame, bool, error) {
	skip, n, first, last := w.in.skip, w.in.n, w.in.first, w.in.last
	if n == 0 {
		return fr, false, nil
	}
	if w.in.held {
		return w.excludeHeld(fr), true, nil
	}
	if w.stamps != nil {
		return w.writeData(ctx, fr, skip)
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
		s := fr.RawSeriesAt(i)
		if err := w.store(ctx, lk, keyRange{
			alignment: alignment,
			samples:   uint32(n),
			first:     first,
			last:      last,
		}, w.in.times, s.Data); err != nil {
			w.putBack()
			return fr, false, err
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
	return fr.ExcludeKeys(w.excluded), len(w.excluded) > 0, nil
}

// excludeHeld returns fr without the keys of w, which a held write leaves out.
func (w *logWriter) excludeHeld(fr channel.Frame) channel.Frame {
	for _, k := range fr.RawKeys() {
		if _, ok := w.byKey[k]; ok || k == w.clock {
			w.excluded = append(w.excluded, k)
		}
	}
	return fr.ExcludeKeys(w.excluded)
}

// takeClock makes w, a writer of data against the stored stamps of its clock, a writer
// of its clock from first, the first stamp of the current write. The take ends the
// writes of w against the stored stamps, so settle runs first. It claims the clock as
// an open at first does, and returns the error of that open. The pin of the clock stays
// until a sync makes the commits before first durable, and that sync waits for their
// stamps. With no such commit pending, the pin goes at once.
func (w *logWriter) takeClock(ctx context.Context, first telem.TimeStamp) error {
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
// session with a start goes on with the stretch that the clock kept when the state
// allows it and the kept stretch has room for n samples. It returns true when skip
// refuses that commit.
func (w *logWriter) stretch(
	ctx context.Context,
	n int64,
	first telem.TimeStamp,
	skip func(channel.Key) bool,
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
		a, err := w.e.Unstored.Next()
		w.number = a.DomainIndex()
		return false, err
	}
	goesOn := w.fresh && w.started
	w.fresh = false
	if goesOn {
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
// its clock counts as a key of w, and so does the series of times of a writer with a
// source, which each frame needs. It returns the clock series and the length, or zero
// when fr holds no series of w.
func (w *logWriter) validate(fr channel.Frame) (telem.Series, int64, error) {
	var (
		clock telem.Series
		n     int64 = -1
		count int
	)
	times := w.clockKey
	if w.stamps != nil && w.stamps.source != 0 {
		times = w.stamps.times
	}
	for i, k := range fr.RawKeys() {
		lk, ok := w.byKey[k]
		if !ok && times != nil && k == times.ch.Key {
			lk, ok = times, true
		}
		if !ok || fr.ShouldExcludeRaw(i) {
			continue
		}
		s := fr.RawSeriesAt(i)
		// The clock takes int64 stamps too.
		if err := lk.ch.ValidateSeries(s); err != nil {
			if key := w.timed(); k == w.timesKey() && key != k {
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
		if k == w.timesKey() {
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
	if times != nil && (times != w.clockKey || times.frame == w.frames) {
		want++
	}
	if count != want {
		return clock, 0, w.missingError()
	}
	return clock, n, nil
}

// missingError returns the error for a frame of the current write that leaves out a key
// of w, or the time of a writer with a source.
func (w *logWriter) missingError() error {
	for _, lk := range w.keys {
		if lk.frame == w.frames {
			continue
		}
		data := make([]channel.Key, 0, len(w.keys))
		for _, d := range w.keys {
			if d.ch.Key != w.clock {
				data = append(data, d.ch.Key)
			}
		}
		return missingChannelError(w.timesKey(), lk.ch.Key, data)
	}
	return w.timeError(errors.Wrap(validate.ErrValidation, "has no time in the write"))
}

// timesKey returns the key of the series of times in a frame of w: its clock, or the
// clock that Writer.Clocks names for a writer with a source.
func (w *logWriter) timesKey() channel.Key {
	if w.stamps != nil && w.stamps.source != 0 {
		return w.stamps.times.ch.Key
	}
	return w.clock
}

// timed returns the channel that an error of the stamps of the current write names,
// since a clock has no name: the first data channel of w in the write, or else of w. It
// returns the clock for a writer of a clock alone.
func (w *logWriter) timed() channel.Key {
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
func (w *logWriter) subject(key channel.Key) (channel.Key, string) {
	if named := w.timed(); key == w.timesKey() && named != key {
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

// store writes the samples of r, a range with no slot, for lk. p holds their bytes, and
// times the stamp of each. At the first keyframe after a commit takes the segment of lk
// to a bound, it starts the next segment: at once when lk has no uncommitted sample,
// and otherwise in the next commit, which splits there.
func (w *logWriter) store(
	ctx context.Context,
	lk *logKey,
	r keyRange,
	times telem.Series,
	p []byte,
) error {
	n, at, starts := w.nextStart(lk, r.samples, p)
	if !starts {
		return w.extend(ctx, lk, r, p)
	}
	if n > 0 {
		before := r
		before.samples, before.last = uint32(n), times.ValueAt[telem.TimeStamp](n-1)
		if err := w.extend(ctx, lk, before, p[:at]); err != nil {
			return err
		}
		r.alignment = r.alignment.AddSamples(uint32(n))
		r.samples -= uint32(n)
		r.first, p = times.ValueAt[telem.TimeStamp](n), p[at:]
	}
	if len(lk.ranges) == 0 {
		if err := w.seal(lk); err != nil {
			return err
		}
		w.signalDue()
		return w.extend(ctx, lk, r, p)
	}
	lk.closeRange()
	lk.w.Split()
	lk.split = len(lk.ranges)
	return w.extend(ctx, lk, r, p)
}

// extend tracks the samples of r, a range with no slot, for lk, and appends their bytes
// p unless w stores nothing.
func (w *logWriter) extend(
	ctx context.Context,
	lk *logKey,
	r keyRange,
	p []byte,
) error {
	w.track(lk, r.alignment, r.samples, r.first, r.last)
	if w.unstored {
		return nil
	}
	return w.append(ctx, lk, p)
}

// nextStart returns the index and the byte offset of the first keyframe of p, which
// holds samples of lk, and true, when the next segment of lk starts there: a commit
// took its open segment to a bound, or a delete asks for its end, and no uncommitted
// sample starts the next one yet.
func (w *logWriter) nextStart(
	lk *logKey,
	samples uint32,
	p []byte,
) (n, at int, ok bool) {
	if !lk.ch.DataType.HasKeyframes() || lk.split > 0 ||
		(!lk.ends && !w.reached(lk, w.e.State.Bounds())) {
		return 0, 0, false
	}
	for ; n < int(samples); n++ {
		sample, size := telem.UnmarshalVariableSample(p[at:])
		if telem.IsKeyframe(lk.ch.DataType, sample) {
			return n, at, true
		}
		at += size
	}
	return 0, 0, false
}

// append appends p to the open segment of lk, which it creates first when lk has none.
func (w *logWriter) append(ctx context.Context, lk *logKey, p []byte) error {
	if !w.waited {
		select {
		case <-w.e.Ready:
		case <-ctx.Done():
			return ctx.Err()
		}
		w.waited = true
	}
	if lk.w == nil {
		if err := w.createSegment(lk); err != nil {
			return err
		}
	}
	if err := lk.w.Write(p); err != nil {
		return channel.Wrap(lk.ch.Key, err)
	}
	lk.dirty = true
	return nil
}

// createSegment creates the next segment of lk, and its directory when lk is new, and
// makes it the open one.
func (w *logWriter) createSegment(lk *logKey) error {
	// A segment in the state tells each later writer that the directory is durable.
	if lk.newDir {
		if err := makeKeyDir(w.e, lk.ch.Key); err != nil {
			return err
		}
		lk.newDir = false
	}
	id, err := w.st.NewSegment(lk.ch.Key)
	if err != nil {
		return err
	}
	h, err := w.e.Files.Create(lk.ch.Key, id)
	if err != nil {
		return err
	}
	cfg := w.segmentConfig(lk, id)
	sw, err := segment.NewWriter(h, cfg)
	if err != nil {
		return errors.Join(err, h.Close())
	}
	// The log holds no Create of a segment whose file the writer cannot use.
	w.entry.Add(&log.Create{
		Segment:  id,
		Key:      lk.ch.Key,
		Clock:    w.clock,
		Version:  cfg.Version,
		DataType: uint8(lk.code),
	})
	lk.h, lk.w, lk.id, lk.committed = h, sw, id, 0
	// The log must not name the file before its directory entry is durable, also
	// when the write below fails.
	lk.dirty = true
	return nil
}

// track adds n samples at alignment a, stamped from first to last, to the ranges of lk.
// It runs before their bytes reach the segment of lk.
func (w *logWriter) track(
	lk *logKey,
	a telem.Alignment,
	n uint32,
	first, last telem.TimeStamp,
) {
	w.landed, w.joined = true, true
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

// ready returns the ranges of lk that the next commit of its segment takes: the ones
// before a split, or else all of them.
func (lk *logKey) ready() []keyRange {
	if lk.split > 0 {
		return lk.ranges[:lk.split]
	}
	return lk.ranges
}

// putBack puts every segment back to its last commit, and ends the stretch.
func (w *logWriter) putBack() {
	for _, lk := range w.keys {
		if lk.w != nil {
			lk.w.PutBack()
		}
		lk.ranges, lk.split = lk.ranges[:0], 0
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
	skip func(channel.Key) bool,
) (telem.TimeStamp, bool, error) {
	held, committed, err := w.commitVisible(ctx, skip)
	if err != nil {
		return 0, false, err
	}
	if !committed {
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
	if int64(len(w.entry.Bytes())) <= w.e.EntryLimit {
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

// commitVisible commits as commit does, and does not sync. It seals only the segments
// that a split ends: it commits the samples before the split, carries the ones from it
// on to a new segment, then commits those. It returns whether skip holds a key with
// samples, and whether it committed any.
func (w *logWriter) commitVisible(
	ctx context.Context,
	skip func(channel.Key) bool,
) (held, committed bool, err error) {
	// clock is nil for a writer that does not write its clock.
	var clock *logKey
	if w.stamps == nil {
		clock = w.keys[0]
	}
	if clock != nil && skip != nil && len(clock.ranges) > 0 && skip(w.clock) {
		return true, false, nil
	}
	held = w.fillBatch(clock, skip)
	skipped := len(w.withheld)
	for len(w.batch) > 0 {
		for _, lk := range w.batch {
			if lk.split > 0 {
				w.withheld = append(w.withheld, lk.ch.Key)
			}
		}
		if err = w.commitBatch(ctx); err != nil {
			return false, false, err
		}
		committed, w.withheld = true, w.withheld[:skipped]
		w.batch = slices.DeleteFunc(w.batch, func(lk *logKey) bool {
			return len(lk.ranges) == 0
		})
		for _, lk := range w.batch {
			if err = w.carry(ctx, lk); err != nil {
				return false, false, err
			}
			w.signalDue()
		}
	}
	return held, committed, nil
}

// commitBatch commits the ready ranges of the keys of batch.
func (w *logWriter) commitBatch(ctx context.Context) error {
	var err error
	if w.stamps != nil {
		err = w.checkStamps()
	}
	if err == nil && !w.unstored {
		err = w.commitRanges(ctx)
	}
	if err != nil {
		w.putBack()
		return err
	}
	for _, lk := range w.batch {
		if lk.w != nil {
			length, _ := lk.w.Commit()
			lk.committed = int64(length)
		}
		if lk.split > 0 {
			lk.ranges, lk.split = slices.Delete(lk.ranges, 0, lk.split), 0
		} else {
			lk.ranges = lk.ranges[:0]
		}
	}
	// A commit leaves out of samples the keys that skip held, so a later commit of such
	// a key can raise the end of a writer of data with no write since.
	if w.samples > 0 || w.stamps != nil {
		end := w.end + 1
		if w.stamps != nil {
			end = max(end, w.lastCommit)
		}
		w.samples, w.lastCommit, w.since = 0, end, end
	}
	return nil
}

// fillBatch sets batch to the keys with samples that skip does not hold, and closes the
// open range of each. It does not ask skip for clock. It returns true when skip holds a
// key with samples.
func (w *logWriter) fillBatch(clock *logKey, skip func(channel.Key) bool) bool {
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

// commitRanges commits the samples of the keys of batch, with one record for each range
// that keys share, in the order of the writes that started them, and of the stamps
// within one write. The state takes the records of a key only in the order of its
// bytes. The state makes all of the records visible or none, and the entry takes them
// only once it does.
func (w *logWriter) commitRanges(ctx context.Context) error {
	w.records = w.records[:0]
	for _, lk := range w.batch {
		// The keys of a write share its ranges, so the record of a range mostly follows
		// that of the range before it.
		at, shared := 0, len(w.records)
		ready := lk.ready()
		for i := range ready {
			r := &ready[i]
			at = w.record(r, at, shared)
			rec := &w.records[at]
			rec.commit.Slots = append(rec.commit.Slots, r.slot)
			at++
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
		if b.Uncertain && !w.e.PartAfter(b.Key, telem.TimeStamp(c.Last)+1) {
			continue
		}
		// A commit that goes on in a stretch changes the time from the end of the
		// commit before it.
		start := telem.TimeStamp(c.First)
		if w.stamps == nil && w.samples > 0 && start == w.first && w.since != 0 {
			start = w.since
		}
		w.history(ctx, store.HistoryChange{
			Key:       b.Key,
			TimeRange: start.Range(telem.TimeStamp(c.Last) + 1),
			Kind:      store.HistoryAdded,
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

// record returns the index of the record in progress of r, which it starts when none of
// the first shared records holds the range of r. It looks at the records from at on
// first.
func (w *logWriter) record(r *keyRange, at, shared int) int {
	at = min(at, shared)
	holds := func(rec logRecord) bool {
		return rec.frame == r.frame && rec.commit.Alignment == uint64(r.alignment) &&
			rec.commit.Samples == r.samples
	}
	if i := slices.IndexFunc(w.records[at:shared], holds); i >= 0 {
		return at + i
	}
	if i := slices.IndexFunc(w.records[:at], holds); i >= 0 {
		return i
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
	return len(w.records) - 1
}

// roll seals each segment that its last commit took to its sealBounds, and carries the
// uncommitted samples of its key to a new segment, as carry does. It also seals each
// segment that endsNow. A key with no uncommitted samples gets its new segment at its
// next write. The next sync logs the Seals, and a take back after a failed sync takes
// the segments back to their durable length. It returns true when it sealed a segment.
func (w *logWriter) roll(ctx context.Context) (bool, error) {
	rolled := false
	for lk := range w.segments() {
		if !w.endsNow(lk) && !w.reached(lk, sealBounds(w.e, lk.ch.DataType)) {
			continue
		}
		if err := w.carry(ctx, lk); err != nil {
			return rolled, err
		}
		rolled = true
	}
	return rolled, nil
}

// endsNow reports whether a delete asked for the end of the segment of lk, and it can
// end now.
func (w *logWriter) endsNow(lk *logKey) bool { return lk.ends && w.canEnd(lk) }

// canEnd reports whether a Seal of the segment of lk now leaves its uncommitted samples
// where they are, and parts no sample from its keyframe.
func (w *logWriter) canEnd(lk *logKey) bool {
	return len(lk.ranges) == 0 && (!w.joined || !lk.ch.DataType.HasKeyframes())
}

// segments returns each key of w and each key of extra. A key of w that another writer
// claims has no open segment.
func (w *logWriter) segments() iter.Seq[*logKey] {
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

// sealBounds returns the bounds at which a commit or an open seals a segment of dt. The
// next segment of a type with keyframes starts at the first one past the bounds of the
// state, so that a read of a segment needs no sample of the segment before it. When no
// keyframe comes, the segment seals at twice those bounds.
func sealBounds(e *store.Engine, dt telem.DataType) state.Bounds {
	b := e.State.Bounds()
	if dt.HasKeyframes() {
		b.Length, b.Pointers, b.Span = 2*b.Length, 2*b.Pointers, 2*b.Span
	}
	return b
}

// reached returns true when the segment of lk is at a bound of b at its last stamp.
func (w *logWriter) reached(lk *logKey, b state.Bounds) bool {
	seg, ok := w.openSegment(lk)
	if !ok {
		return false
	}
	last, ok := seg.Pointers.Last()
	if !ok {
		return b.Reached(seg, 0)
	}
	return b.Reached(seg, last.Last)
}

// openSegment returns the open segment that w holds for lk, or false when it holds
// none. A Drop of the key can take the segment out of the state at any time.
func (w *logWriter) openSegment(lk *logKey) (state.Segment, bool) {
	if lk.w == nil {
		return state.Segment{}, false
	}
	ch := w.e.State.Channel(lk.ch.Key)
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
	w.leaveSegment(lk)
	return nil
}

// leaveSegment takes lk off its segment, which is sealed, and keeps the file for the
// next sync.
func (w *logWriter) leaveSegment(lk *logKey) {
	w.sealed = append(w.sealed, keyedHandle{key: lk.ch.Key, h: lk.h})
	lk.h, lk.w, lk.split, lk.ends = nil, nil, 0, false
}

// keyedHandle is a segment file of the channel key, sealed or open, that a sync must
// still make durable. A failed sync names the key.
type keyedHandle struct {
	key channel.Key
	h   *segment.Handle
}

// endStretch commits, then breaks the stretch of a writer of its clock, and ends each
// segment that a delete asked for. A writer that does not write its clock leaves the
// stretches of the clock. When skip holds a key, it commits nothing, keeps the stretch,
// and returns true. When keep holds a key after the commit, it keeps the stretch and
// returns true.
func (w *logWriter) endStretch(
	ctx context.Context,
	skip, keep func(channel.Key) bool,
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
	if err := w.breakStretch(); err != nil {
		return false, err
	}
	w.joined = false
	for lk := range w.segments() {
		if !w.endsNow(lk) {
			continue
		}
		if err := w.seal(lk); err != nil {
			return false, err
		}
		w.signalDue()
	}
	return false, nil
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
}

// holdsClock returns true when w writes its clock and claims it.
func (w *logWriter) holdsClock() bool {
	lk, ok := w.byKey[w.clock]
	return ok && lk.unclaimed == nil
}

// movable returns each of keys that w claims and that to writes and does not claim.
func (w *logWriter) movable(to *logWriter, keys []channel.Key) []*logKey {
	var moved []*logKey
	for _, dst := range to.keys {
		if dst.unclaimed == nil || !slices.Contains(keys, dst.ch.Key) {
			continue
		}
		if lk, ok := w.byKey[dst.ch.Key]; ok && lk.unclaimed == nil {
			moved = append(moved, lk)
		}
	}
	return moved
}

// syncStored syncs w as sync does, without a wait. It returns an error that wraps
// state.ErrStampsNotDurable, and syncs nothing, while the stamps that its commits need
// are not durable.
func (w *logWriter) syncStored(ctx context.Context) error {
	err := w.st.StampsDurable(w.clock, w.needStamps()...)
	if errors.Is(err, state.ErrStampsNotDurable) {
		return err
	}
	return w.syncIn(ctx, false, false)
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
	fr channel.Frame,
	skip func(channel.Key) bool,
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
	skip func(channel.Key) bool,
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
// open segment. A writer with a start that claims its clock goes on with the stretch
// that the clock kept. It returns the refusal of the first of wanted that another
// writer claims.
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
func (w *logWriter) heldOrSkipped(k channel.Key) bool {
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
// sync while it waits for w. A takeover can then take keys of w, so it reads what it
// needs again under the lock.
func (w *logWriter) waitStamps(ctx context.Context, wait bool) error {
	var syncErr error
	for asked := false; ; asked = true {
		needs := w.needStamps()
		if len(needs) == 0 {
			return nil
		}
		err := w.st.StampsDurable(w.clock, needs...)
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
		// Once the lock is released, another writer can fill the commits again, and w
		// can move to another clock.
		clock, commits := w.clock, make([]*log.Commit, len(needs))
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
					return w.st.WaitStamps(ctx, clock, commits...)
				})
			}
		})
		// The wait can fail for commits that w no longer has, so after any other error
		// the next StampsDurable decides for those that it still has.
		if waitEnded(err) || errors.Is(err, store.ErrDBClosed) {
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
	waitCtx, release := w.e.Appends.Bind(ctx)
	defer release()
	err := wait(waitCtx)
	if err != nil && w.e.Appends.ClosingStarted() {
		return errors.Join(err, store.ErrDBClosed)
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
	if !w.e.Appends.Enter() {
		return store.ErrDBClosed
	}
	defer w.e.Appends.Exit()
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
	if w.reclaimable.Swap(false) {
		if err = w.sealReclaimable(true); err != nil {
			return err
		}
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
		// The wait comes first, since a takeover can change the keys of w in it.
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
	for lk := range w.segments() {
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
func (f *flight) fly(e *store.Engine) {
	if f.syncErr = syncHandles(e, f.handles); f.syncErr != nil {
		return
	}
	for i := range f.entries {
		if f.entries[i].Len() == 0 {
			continue
		}
		ack := e.Log.Append(&f.entries[i])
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
		for lk := range w.segments() {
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
func syncHandles(e *store.Engine, hs []keyedHandle) error {
	handles := make([]*segment.Handle, len(hs))
	for i, s := range hs {
		handles[i] = s.h
	}
	errs := e.Files.SyncEach(handles)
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
		w.history(ctx, store.HistoryChange{
			Key:       t.Key,
			TimeRange: t.TimeRange,
			Kind:      store.HistoryLost,
		})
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
	w.e.ErrorHandler(errors.Join(errs...))
}

// flush logs the entry and waits until it is durable. The state holds the Seals of an
// entry that the log refuses.
func (w *logWriter) flush() error {
	if w.entry.Len() == 0 {
		return nil
	}
	ack := w.e.Log.Append(&w.entry)
	w.resetEntry()
	_, err := ack.Wait()
	return err
}

// close seals each held segment that a delete left with space to give back, syncs,
// releases the claims of w, and closes its segment files. An unstored writer holds none
// of them. Once the engine starts to close, close only closes the files, and returns
// ErrDBClosed. After a sync with every sample committed, the clock keeps the stretch of
// w for the next session. It reports its history changes on ctx.
func (w *logWriter) close(ctx context.Context) error {
	if !w.e.Appends.Enter() {
		return errors.Join(store.ErrDBClosed, w.closeFiles())
	}
	defer w.e.Appends.Exit()
	if w.unstored {
		return nil
	}
	err := w.sealReclaimable(false)
	err = errors.Join(err, w.syncWith(ctx, false, false))
	// A writer that does not write its clock has no stretch to keep.
	var kept state.Stretch
	if err == nil && w.samples == 0 && w.stamps == nil {
		kept = state.Stretch{Number: w.number, Next: w.next, Last: w.last, Step: w.step}
	}
	err = errors.Join(err, w.st.CloseKeeping(kept), w.closeFiles())
	// A Delete of a key that w claims waits for this close.
	w.e.AskDelete()
	return err
}

// sealReclaimable seals each open segment of w that a delete emptied, or left with
// enough dead bytes for a rewrite: on a full disk no switch comes to seal it, and only
// a sealed segment gives space back. When w goes on with its segments, it marks each
// one that cannot end now, which then ends at its next commit or keyframe. An entry
// with no other record can use the delete reserve of the log.
func (w *logWriter) sealReclaimable(goesOn bool) error {
	keep := set.New[channel.Key]()
	if goesOn {
		for lk := range w.segments() {
			if lk.w != nil && !w.canEnd(lk) {
				keep.Add(lk.ch.Key)
			}
		}
	}
	seals, kept, err := w.st.SealReclaimable(keep)
	if err != nil {
		return err
	}
	ends := set.New(kept...)
	for lk := range w.segments() {
		if lk.w == nil {
			continue
		}
		i, sealed := slices.BinarySearchFunc(
			seals,
			lk.id,
			func(s log.Seal, id uint64) int {
				return cmp.Compare(s.Segment, id)
			},
		)
		if sealed {
			w.entry.AddDeleteSeal(&seals[i])
			w.leaveSegment(lk)
		} else if ends.Contains(lk.ch.Key) {
			lk.ends = true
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
	for lk := range w.segments() {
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
func oneSeriesPerChannelError(key channel.Key, of string) error {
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
	key channel.Key,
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
func missingChannelError(clock, missing channel.Key, data []channel.Key) error {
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
