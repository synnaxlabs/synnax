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
	"context"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

const (
	// logSwitchInterval is how old the last switch gets before a log that holds an
	// entry switches, so that the seals of a switch run on a log that fills slowly.
	logSwitchInterval = 24 * time.Hour
	// restartRetryInterval is the wait between two tries of a refused recovery entry.
	restartRetryInterval = time.Second
	// stampSize is the stream bytes of one stamp of a clock.
	stampSize = 8
)

// engine is the pointer log layout of a DB: the state owner, the log owner, the
// checkpointer, and the budget of the segment file handles.
type engine struct {
	alamos.Instrumentation
	// errorHandler gets each error that the engine survives and no call returns.
	errorHandler func(error)
	// clearHandler gets the marker of each fault of errorHandler that cleared.
	clearHandler func(error)
	// clearDue reports whether the next head that commits calls clearHandler: the first
	// head of an Open, since an earlier one may have failed a head write, and the first
	// after each failed head write.
	clearDue atomic.Bool
	fs       xfs.FS
	clock    xtime.Clock
	exec     func(f func())
	// steps runs each step of the owners, or is nil to run them on their own
	// goroutines.
	steps func(f func())
	state *state.State
	log   *log.Log
	ckpt  *checkpoint.Owner
	// files opens the segment files.
	files *files
	// links are the replayed Commits that a repair of a torn tail reads. Only recovery
	// writes them.
	links commitLinks
	// rewrites wakes the compactor.
	rewrites rewriteSignal
	// rewritesOld is true with WithVersion0Rewritable.
	rewritesOld bool
	// bounds are the bounds at which an open segment seals.
	bounds state.Bounds
	// lateBounds are the bounds at which an open segment of a type with keyframes seals
	// when no keyframe came since bounds.
	lateBounds state.Bounds
	// reserve is the delete reserve of the log.
	reserve int64
	// entryLimit is the size of the records since the last sync at which a commit
	// queues its entry and signals SyncDue, so that each entry fits in one log frame
	// and one log file.
	entryLimit int64
	// partSize is the size of the sealed segment records in a head at which a switch
	// moves them to a part, or zero for the default of the checkpoint owner.
	partSize int
	// cursors, readers, and views pool the *logCursor, *logReader, and *logView
	// values that a Close gave back, for the reads of every key. A Close clears each
	// value first, so a pooled value holds nothing of its key or its read, and no value
	// that a cursor, a reader, or an iterator returned holds pooled memory.
	cursors, readers, views sync.Pool
	// reads holds the Reads of each key that the iterators of the key share.
	reads keyReads
	// switched is the generation of a log that recovery made live, or zero, and
	// switchedHead is the state before the first entry of that log, until run gives it
	// to the checkpointer to write as the head of the log.
	switched     uint64
	switchedHead *state.Snapshot
	// pending is the recovery entry that the log refused, or nil once it is durable.
	pending atomic.Pointer[pendingRestart]
	// orphanHead is the state that recovery replayed, until the orphan pass ends. The
	// pass keeps the files that it names, also those that a later repair drops.
	orphanHead *state.Snapshot
	// converted is true when the open converted the old layout.
	converted bool
	// unread holds the old files and directories that the conversion left unread.
	unread []UnreadFile
	// ready is closed once the orphan pass is done. A writer waits for it before its
	// first segment file write, new or taken over, so it never writes to a file that
	// the pass cuts. Delete waits for it before it logs its intents, and
	// DeleteTimeRange before it logs a Tombstone.
	ready chan struct{}
	// unstored gives out the alignment numbers of unstored writers, from the
	// telem.LeadingDomainAt of the time of the open.
	unstored *telem.AlignmentCounter
	// stored holds the keys that held a segment when recovery ended.
	stored set.Set[ChannelKey]
	// cover holds the dead segments until their files may go.
	cover cover
	// keys holds the keys that a call may not use, and the recorded clocks.
	keys keys
	// deletes asks Run to remove the files of the keys with a live delete intent.
	deletes chan struct{}
	// closeErr is the error that run returns, which Close of the DB returns again.
	closeErr error
	// appends tracks active seeks, reads, writer syncs, writer closes, and range
	// deletes, which the stop of run waits for. After the stop starts, a writer closes
	// only its own files.
	appends *appendGate
	// drained closes once appends drained in the stop of run. The state stops after it.
	drained chan struct{}
	// logStopped closes once the log stops in the stop of run. The checkpointer stops
	// after it.
	logStopped chan struct{}
}

// openEngine recovers the database of the root of o, or makes a new one in an empty
// root or from the old layout in the root, and returns the recovered state.
func openEngine(o *options) (*engine, *state.Snapshot, error) {
	r := &recovery{fs: o.fs, logSize: o.logFileSize, held: o.identity}
	old, err := r.list()
	if err != nil {
		return nil, nil, err
	}
	// pickHead removes each head that is not complete, and such a head can be all that
	// shows that its log is lost.
	if err = r.checkLogs(); err != nil {
		return nil, nil, err
	}
	snapshot, err := r.pickHead()
	if err != nil {
		return nil, nil, err
	}
	e := newEngine(o)
	bounds := state.Bounds{Length: int64(o.fileSize)}.OrDefault()
	created := snapshot == nil
	if created {
		if snapshot, e.unread, err = e.create(o, r, old, bounds.Pointers); err != nil {
			return nil, nil, err
		}
	}
	e.converted = created && old
	e.stored = storedKeys(snapshot)
	// A head whose sealed segment records pass the part size, such as the head of a
	// conversion, asks for a switch, which moves them to a part.
	sealedSize, oversized := checkpoint.Oversized(snapshot, e.partSize)
	if err = e.openState(o, r, snapshot, bounds); err != nil {
		return nil, nil, err
	}
	// A conversion whose state breaks a rule leaves the root to the old layout, so
	// head 1 commits only once its state loads.
	if created {
		if err = r.commit(o, snapshot); err != nil {
			return nil, nil, err
		}
	}
	e.bounds = e.state.Bounds()
	e.lateBounds = state.Bounds{
		Length:   2 * e.bounds.Length,
		Pointers: 2 * e.bounds.Pointers,
		Span:     2 * e.bounds.Span,
	}
	if e.files, err = newFiles(o.fs, r.db, o.executor, o.readsChecked); err != nil {
		return nil, nil, err
	}
	if err = e.recover(r); err != nil {
		return nil, nil, err
	}
	// A pending repair has no log yet, so the next switch moves them.
	if oversized && e.restartError() == nil {
		restart := e.askSwitch()
		o.L.Info(
			"asked for a switch that moves the sealed segment records of the head to a "+
				"part",
			zap.Uint64("head", r.head.Generation),
			zap.Int("sealed_size", sealedSize),
			zap.Bool("restart", restart),
		)
	}
	// Readers see the recovered state before Run.
	e.orphanHead = e.state.EndReplay()
	return e, e.orphanHead, nil
}

// newEngine returns an engine of o with no state.
func newEngine(o *options) *engine {
	unstored := telem.LeadingDomainAt(telem.NewTimeStamp(o.clock.Now()))
	return &engine{
		Instrumentation: o.Instrumentation,
		errorHandler:    o.errorHandler,
		clearHandler:    o.clearHandler,
		fs:              o.fs,
		clock:           o.clock,
		partSize:        int(o.partSize),
		exec:            o.executor,
		steps:           o.steps,
		ready:           make(chan struct{}),
		deletes:         make(chan struct{}, 1),
		unstored:        telem.NewAlignmentCounter(unstored),
		reserve:         o.logDeleteReserve,
		entryLimit:      log.EntryLimitAt(o.logDeleteReserve),
		cover:           newCover(),
		keys:            newKeys(),
		rewrites:        newRewriteSignal(),
		rewritesOld:     o.version0Room != nil,
		appends:         newAppendGate(),
		drained:         make(chan struct{}),
		logStopped:      make(chan struct{}),
	}
}

// openState opens the state of e on snapshot, the state of the head that r picked.
func (e *engine) openState(
	o *options,
	r *recovery,
	snapshot *state.Snapshot,
	bounds state.Bounds,
) error {
	cfg := stateConfig(o)
	cfg.Append, cfg.OnHead, cfg.OnDead = e.append, e.onHead, e.pushDead
	cfg.Preload, cfg.Bounds, cfg.After = e.preload, bounds, e.drained
	cfg.Generation, cfg.Parts = r.head.Generation, r.parts.Parts()
	var err error
	e.state, err = state.Open(cfg, snapshot)
	return err
}

// stateConfig returns the config of the state of the root of o, without the hooks of
// its owner.
func stateConfig(o *options) state.Config {
	return state.Config{
		Versions: set.New[uint16](
			0, segment.RawVersion, segment.ProgressionVersion, segment.KeyframeVersion,
		),
		Version:    segment.VersionOf,
		Threshold:  o.gcCfg.Threshold,
		Block:      segment.BlockSize,
		EntryLimit: log.EntryLimitAt(o.logDeleteReserve),
		Executor:   o.steps,
		Bounds:     state.Bounds{Length: int64(o.fileSize)},
		Now:        func() telem.TimeStamp { return telem.NewTimeStamp(o.clock.Now()) },

		Version0Rewritable: o.version0Room != nil,
	}
}

// create makes a new database in a root with no head that passes: it removes the head
// and log files that a cut-short create left, and draws the identity. In a root of the
// old layout, it converts the old layout into segments of at most pointers pointers.
// It returns the state of head 1, which commit writes, and the old files and channel
// directories that the conversion left unread.
func (e *engine) create(
	o *options,
	r *recovery,
	old bool,
	pointers int,
) (*state.Snapshot, []UnreadFile, error) {
	if err := r.create(o); err != nil {
		return nil, nil, err
	}
	if old {
		return convertRoot(o, r.db, pointers)
	}
	return &state.Snapshot{}, nil, nil
}

// create removes the head and log files that a cut-short create left in the root of r,
// and draws the identity of a new database.
func (r *recovery) create(o *options) error {
	for _, g := range r.heads {
		if err := o.fs.Remove(checkpoint.Name(g)); err != nil {
			return err
		}
	}
	for _, g := range r.logs {
		if err := o.fs.Remove(log.Name(g)); err != nil {
			return err
		}
	}
	if err := o.fs.SyncDir(""); err != nil {
		return err
	}
	db := o.random.Uint64()
	for db == 0 {
		db = o.random.Uint64()
	}
	r.db, r.head = db, checkpoint.Header{DB: db, Generation: 1}
	r.parts = &checkpoint.Index{}
	return nil
}

// commit has the caller store the identity that create drew, then writes snapshot, the
// state that create returned, as head 1 over the file of log 1, whose header the log
// writes at its start.
func (r *recovery) commit(o *options, snapshot *state.Snapshot) error {
	if err := log.Prepare(o.fs, 1, o.logFileSize); err != nil {
		return err
	}
	if err := o.identityStore(r.db); err != nil {
		return err
	}
	if err := checkpoint.Write(o.fs, r.db, 1, snapshot); err != nil {
		return err
	}
	r.heads, r.logs = []uint64{1}, []uint64{1}
	return nil
}

// recover replays the log, and makes a first frame durable before any segment can
// change. After an unclean stop, the frame holds the repairs of the short tails and a
// Restart. After a clean stop, it is a plain mark, so that the next Open checks the
// tails when a writer tore a shared disk block before its first entry.
func (e *engine) recover(r *recovery) (err error) {
	// The replay reads parts through the cache of the checkpoint owner, so the owner
	// comes before the log that it calls.
	if e.ckpt, err = checkpoint.New(checkpoint.Config{
		FS:      e.fs,
		DB:      r.db,
		LogSize: r.logSize,
		OnPrepared: func(next uint64, failed error) {
			e.log.Prepared(next, failed)
		},
		OnFailed:       e.checkpointFault,
		Executor:       e.steps,
		SwitchInterval: logSwitchInterval,
		Clock:          e.clock,
		Switch:         func() { e.log.Switch() },
		Parts:          r.parts,
		PartSize:       e.partSize,
		Live:           r.head.Generation,
		After:          e.logStopped,
		OnParted:       e.parted,
	}); err != nil {
		return err
	}
	e.clearDue.Store(true)
	e.links.begin(e.state.Unsealed())
	if err = r.replay(e.replay); err != nil {
		return err
	}
	e.links.end(e.state.Unsealed())
	if err = r.rewrite(); err != nil {
		return err
	}
	if r.fresh {
		return e.resume(r)
	}
	var (
		checks  tails
		records []log.Record
	)
	if !r.clean || r.frameStart()+log.FrameHeaderSize > r.size {
		checks = e.scanTails()
		if len(checks.damaged) > 0 {
			records = e.repairTails(e.state.ReplaySnapshot(), &checks)
		}
		records = append(records, &log.Restart{})
	}
	if err = r.restart(records); err != nil {
		checks.report(e, nil)
		r.buf, r.last, r.following = nil, nil, nil
		r.dec = log.Decoder{}
		e.deferRestart(pendingRestart{r: r, records: records, causes: checks.errs}, err)
		return nil
	}
	if r.switched {
		e.switched, e.switchedHead = r.gen, e.state.ReplaySwitch(r.gen)
	}
	if len(records) > 0 {
		if err = e.state.Replay(r.pos.Sequence-1, records); err != nil {
			return err
		}
		checks.report(e, records)
	}
	return e.resume(r)
}

func (e *engine) resume(r *recovery) (err error) {
	cfg := log.Config{
		FS:            e.fs,
		Executor:      e.steps,
		OnDurable:     e.durable,
		OnRefused:     e.refused,
		OnCovered:     e.covered,
		OnFailed:      e.logFailed,
		Prepare:       e.prepare,
		OnSwitched:    e.switchedTo,
		DB:            r.db,
		Generation:    r.gen,
		Sequence:      r.first,
		DeleteReserve: e.reserve,
		After:         e.state.Done(),
	}
	if r.fresh {
		e.log, err = log.Start(cfg)
	} else {
		e.log, err = log.Resume(cfg, r.pos)
	}
	return err
}

// askSwitch asks the log for a switch and returns at once, so that a switch that cannot
// run does not keep the database from opening. The log switches only once it holds an
// entry, so askSwitch first logs a Restart, and returns true, when no segment is open.
// With an open segment, the first write starts the switch: a writer can take over an
// open segment, and a Restart would seal it.
func (e *engine) askSwitch() bool {
	open := false
	for range e.state.Unsealed() {
		open = true
		break
	}
	if !open {
		var entry log.Entry
		entry.Add(&log.Restart{})
		e.log.Append(&entry)
	}
	e.log.Switch()
	return !open
}

// checkpointFault hands err, the fault of the switch of a head, to the error handler,
// and makes a clear due after a failed head write.
func (e *engine) checkpointFault(_ uint64, err error) {
	if errors.Is(err, ErrCheckpointFailed) {
		e.clearDue.Store(true)
	}
	e.errorHandler(err)
}

// checkpointed hands ErrCheckpointFailed to the clear handler when a clear is due.
func (e *engine) checkpointed() {
	if e.clearDue.Swap(false) {
		e.clearHandler(ErrCheckpointFailed)
	}
}

// parted hands the state what a head holds: the tags of the records in its parts, the
// part range of each key, its parts, and the kills that it carries. As the state
// publishes them, cover takes the parts that the head dropped, which reads registered
// before then may still use. The checkpoint owner calls it at each head that commits,
// so it also calls checkpointed.
func (e *engine) parted(
	generation uint64,
	tags []state.Tag,
	ranges []state.PartRange,
	parts []state.Part,
	carried []state.Kill,
	dropped []uint64,
) {
	e.checkpointed()
	retire := func(count uint64) {
		e.L.Debug(
			"the state takes the parts of a head",
			zap.Uint64("generation", generation),
		)
		e.cover.Lock()
		for _, id := range dropped {
			e.cover.parts = append(e.cover.parts, retired{id: id, count: count})
		}
		free := e.free()
		e.cover.Unlock()
		e.unlinkLater(free)
	}
	if err := e.state.Parted(
		generation,
		tags,
		ranges,
		parts,
		carried,
		retire,
	); err != nil && !e.appends.closingStarted() {
		e.errorHandler(errors.Wrap(err, "state refused what a head holds"))
	}
}

// Pending recovery admits readers of the replayed state. Run starts no owners
// until the first entry is durable, so no later entry or mark can pass it.
type pendingRestart struct {
	r       *recovery
	records []log.Record
	causes  []error
	err     error
}

// deferRestart reports err and refuses writes with it until a retry of p succeeds. It
// does nothing when err repeats the refusal of p, so each refusal is reported once.
func (e *engine) deferRestart(p pendingRestart, err error) {
	err = errors.Wrap(err, "segment repair pending, writes disabled")
	if p.err != nil && p.err.Error() == err.Error() {
		return
	}
	p.err = err
	e.pending.Store(&p)
	e.errorHandler(errors.Join(p.err, errors.Join(p.causes...)))
}

func (e *engine) restartError() error {
	if p := e.pending.Load(); p != nil {
		return p.err
	}
	return nil
}

func (e *engine) waitRestart(ctx context.Context, err error) bool {
	if errors.Is(err, log.ErrSyncFailed) || errors.Is(err, errRestartSize) {
		<-ctx.Done()
		return false
	}
	wake := make(chan struct{})
	timer := e.clock.RunAt(
		e.clock.Now().Add(restartRetryInterval),
		func() { close(wake) },
	)
	select {
	case <-ctx.Done():
		timer.Stop()
		return false
	case <-wake:
		return ctx.Err() == nil
	}
}

func (e *engine) retryRestart(ctx context.Context) error {
	for ctx.Err() == nil && e.waitRestart(ctx, e.restartError()) {
		p := e.pending.Load()
		if err := p.r.restart(p.records); err != nil {
			e.deferRestart(*p, err)
			continue
		}
		if p.r.switched {
			e.switched, e.switchedHead = p.r.gen, e.state.ReplaySwitch(p.r.gen)
		}
		if len(p.records) > 0 {
			if err := e.state.FinishRestart(p.r.pos.Sequence-1, p.records); err != nil {
				return err
			}
		}
		if len(p.records) > 1 {
			checks := tails{errs: p.causes}
			checks.report(e, p.records)
		}
		if err := e.resume(p.r); err != nil {
			return err
		}
		e.pending.Store(nil)
		break
	}
	return nil
}

func (e *engine) append(entry *log.Entry) { e.log.Append(entry) }

// durable hands a durable entry to the state, tells rewrites which records a delete
// changed, and signals it for a record that may make a candidate. A refusal fails the
// state, whose later calls return the error, so the hook only hands it to the error
// handler. Once the stop of run starts, the state stops before the log and run returns
// its error, so the hooks of the log hand no error of the state to the error handler.
func (e *engine) durable(sequence uint64, records []log.Record) {
	if err := e.state.Durable(sequence, records); err != nil &&
		!e.appends.closingStarted() {
		e.errorHandler(
			errors.Wrapf(err, "state refused the durable log entry %d", sequence),
		)
	}
	rewrites := false
	for _, r := range records {
		switch r := r.(type) {
		case *log.Tombstone:
			rewrites = true
			e.rewrites.change(r.Key, telem.TimeRange{
				Start: telem.TimeStamp(r.Start),
				End:   telem.TimeStamp(r.End),
			})
		case *log.Seal:
			rewrites = true
		}
	}
	if rewrites {
		e.rewrites.signal()
	}
}

// logFailed hands the fault that fails the log to the error handler, since no write is
// durable after it until a restart. Once the stop of run starts, run returns the fault
// instead.
func (e *engine) logFailed(err error) {
	if e.appends.closingStarted() {
		return
	}
	msg := "the log failed, and no write is durable until the next Open"
	if errors.Is(err, log.ErrSyncFailed) {
		msg = "the log failed a sync, and no write is durable until the next Open"
	}
	e.errorHandler(errors.Wrap(err, msg))
}

// refused hands an entry that the log refused to the state. The state fails the
// requests that wait for it, and returns no error of its own.
func (e *engine) refused(records []log.Record, err error) {
	if stateErr := e.state.Refused(records, err); stateErr != nil &&
		!e.appends.closingStarted() {
		e.errorHandler(errors.Wrap(stateErr, "state failed a refused log entry"))
	}
}

func (e *engine) prepare(next uint64) { e.ckpt.Prepare(next) }

// switchedTo hands a switch of the log to the state, which takes the snapshot of the
// head there. The state fails itself on an error, and its later calls return it.
func (e *engine) switchedTo(generation uint64) {
	if err := e.state.Switch(generation); err != nil && !e.appends.closingStarted() {
		e.errorHandler(
			errors.Wrapf(err, "state failed the switch to log %d", generation),
		)
	}
}

func (e *engine) onHead(
	generation uint64,
	s *state.Snapshot,
) {
	e.ckpt.Head(generation, s)
}

// askDelete asks Run to remove the files of the deleted keys, and returns at once.
func (e *engine) askDelete() {
	select {
	case e.deletes <- struct{}{}:
	default:
	}
}

// background is the work that the caller of run gives it.
type background struct {
	// segment gets each segment that the orphan pass finds, before start.
	segment func(ChannelKey, state.Segment)
	// start starts the work once the orphan pass is done, which would remove a file in
	// progress. The work ends with ctx or at the returned stop, which waits for it.
	start func(ctx context.Context) (stop func())
	// removeDeleted removes the files of the deleted keys.
	removeDeleted func(ctx context.Context)
}

// run runs the owners until ctx is done or an owner fails, then stops them in order. It
// runs the orphan pass first, then starts work, and removes the files of the deleted
// keys for each ask of askDelete.
//
// The stop first stops work, and waits for it to end. It then waits for the writer
// syncs, writer closes, and range deletes in progress, then stops the state, so no Seal
// reaches the log after it stops, then the log, so that its queued entries and its mark
// reach the file, then the checkpointer. It then stops cover from removing files, and
// waits for the unlinks in flight, so no file goes after run returns. The next Open
// removes the files that a read still held.
func (e *engine) run(ctx context.Context, work background) error {
	count := e.register()
	if e.pending.Load() != nil {
		if err := e.retryRestart(ctx); err != nil || e.pending.Load() != nil {
			e.appends.close()
			e.orphanHead = nil
			e.unregister(count)
			return e.finish(err)
		}
	}
	if e.switched != 0 {
		e.onHead(e.switched, e.switchedHead)
		e.switchedHead = nil
	}
	g, ctx := errgroup.WithContext(ctx)
	var stateErr, logErr error
	// served closes once the orphan pass, each removal of deleted files, and work end,
	// as they need the state and the log.
	served := make(chan struct{})
	g.Go(func() error {
		<-served
		e.appends.close()
		close(e.drained)
		return nil
	})
	g.Go(func() error {
		stateErr = e.state.Run(ctx)
		return stateErr
	})
	g.Go(func() error {
		defer close(e.logStopped)
		logErr = e.log.Run(ctx)
		return logErr
	})
	g.Go(func() error {
		e.ckpt.Run(ctx)
		return nil
	})
	e.orphanPass(work.segment)
	e.unregister(count)
	close(e.ready)
	stop := work.start(ctx)
	e.serve(ctx, work.removeDeleted)
	stop()
	close(served)
	if waitErr := g.Wait(); invariants.Enabled && waitErr != nil &&
		stateErr == nil && logErr == nil {
		panic(
			errors.Wrap(waitErr, "cesium: an owner group error that no owner returned"),
		)
	}
	return e.finish(errors.Join(logErr, stateErr))
}

// orphanPass runs the orphan pass on the executor, and gives segment each segment that
// it finds. It reports a failed pass to the error handler.
func (e *engine) orphanPass(segment func(ChannelKey, state.Segment)) {
	orphaned := make(chan error, 1)
	e.exec(func() { orphaned <- e.orphans(e.orphanHead, segment) })
	if err := <-orphaned; err != nil {
		e.errorHandler(errors.Mark(errors.Wrap(
			err,
			"the orphan pass failed, and the next start runs it again",
		), ErrCleanFailed))
	}
	e.orphanHead = nil
}

func (e *engine) finish(err error) error {
	e.cover.Lock()
	e.cover.closed = true
	e.cover.Unlock()
	e.cover.waitAll()
	e.closeErr = errors.Join(err, e.files.close())
	return e.closeErr
}

// serve calls removeDeleted each time askDelete asks, until ctx is done.
func (e *engine) serve(ctx context.Context, removeDeleted func(context.Context)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.deletes:
			removeDeleted(ctx)
		}
	}
}

// replay applies the records of one recovered entry to the state, and keeps stored
// current. It sends the error of a part that it cannot read to the error handler for
// two kinds of entry. It skips an entry of Checks: their segments stay unchecked, and a
// later pass checks them. For an entry with a Replace, it takes the copy, and ends the
// record of the old segment in the part.
func (e *engine) replay(sequence uint64, records []log.Record) error {
	for _, r := range records {
		switch r := r.(type) {
		case *log.Create:
			e.stored.Add(r.Key)
		case *log.Drop:
			e.stored.Remove(r.Key)
		}
		e.links.replay(r)
	}
	err := e.state.Replay(sequence, records)
	if !errors.Is(err, ErrPartReadFailed) {
		return err
	}
	checks, replaces := true, false
	for _, r := range records {
		if _, ok := r.(*log.Check); !ok {
			checks = false
		}
		if r, ok := r.(*log.Replace); ok {
			e.state.Gone(r.Old)
			replaces = true
		}
	}
	if replaces {
		e.errorHandler(errors.Wrapf(
			err,
			"the replay of entry %d ended the record of a copied segment unread",
			sequence,
		))
		return e.state.Replay(sequence, records)
	}
	if !checks {
		return err
	}
	e.errorHandler(errors.Wrapf(
		err,
		"the replay skipped the Checks of entry %d, whose segments stay unchecked",
		sequence,
	))
	return e.state.Replay(sequence, nil)
}

// orphans removes each segment file of a channel directory that neither snapshot nor a
// live record in a part names, and each check file of a segment that neither names as
// checked, and cuts each named segment file to its committed length. It calls each with
// every live segment that it names, once or more. It leaves the directory of a key that
// a part it cannot read can hold, and sends the error of each such part to the error
// handler. It handles the files of old compactions in each channel directory through
// oldCompaction. Last, unless the open converted, it removes the copies of old
// truncates and the directories that an old delete renamed, so a leftover that it fails
// to remove stops no cleanup of a segment file. The old layout reads no file that goes,
// so an undo after the pass loses no sample. The checkpointer cleans the root.
func (e *engine) orphans(
	snapshot *state.Snapshot,
	each func(key ChannelKey, seg state.Segment),
) error {
	named := make(map[uint64]int64)
	checked := set.New[uint64]()
	keep := func(key ChannelKey, seg state.Segment) {
		com := e.files.committed(key, seg)
		named[seg.ID] = max(named[seg.ID], com.FileOffset(com.Length))
	}
	files := make(map[oldFile]int)
	olds := oldNames{live: set.New[string](), dead: e.deadOldNames()}
	name := func(key ChannelKey, seg state.Segment) {
		each(key, seg)
		if seg.Checked {
			checked.Add(seg.ID)
		}
		if seg.File != 0 {
			files[oldFile{key: key, n: seg.File}]++
			olds.live.Add(names.Data(key, seg.ID, seg.File))
			return
		}
		keep(key, seg)
	}
	// A read registered before a repair at Run can use a segment of snapshot that the
	// repair took out. Cover removes its file once no such read remains.
	keys := make([]ChannelKey, len(snapshot.Channels))
	for i, ch := range snapshot.Channels {
		keys[i] = ch.Key
		for seg := range ch.All() {
			if seg.Checked {
				checked.Add(seg.ID)
			}
			if seg.File == 0 && seg.Part == 0 {
				keep(ch.Key, *seg)
			}
		}
	}
	unread := set.New[ChannelKey]()
	if err := e.scanSegments(keys, name, func(p state.Part, chs []*state.Channel) {
		for i, ch := range chs {
			if mayHold(p, ch) {
				unread.Add(keys[i])
			}
		}
	}); err != nil {
		e.countOldFiles(nil, nil)
		return err
	}
	e.countOldFiles(files, unread)
	detached, copies, err := e.sweepDirs(keys, unread, named, checked, olds)
	if err != nil {
		return err
	}
	return e.removeOld(copies, detached)
}

// oldNames holds the names of the old data files of live segments, and those of the
// segments that were dead before the orphan pass, whose unlink can be in progress.
type oldNames struct{ live, dead set.Set[string] }

// deadOldNames returns the name of the old data file of each dead segment of cover.
func (e *engine) deadOldNames() set.Set[string] {
	dead := set.New[string]()
	e.cover.Lock()
	defer e.cover.Unlock()
	for _, d := range e.cover.dead {
		if d.File != 0 {
			dead.Add(names.Data(d.Key, d.Segment, d.File))
		}
	}
	return dead
}

// warnUnnamed logs info, the file name, when it is an old data file with bytes that
// olds does not hold. No later open removes it.
func (e *engine) warnUnnamed(name string, info xfs.FileInfo, olds oldNames) {
	if _, old := names.ParseOldData(info.Name()); !old || info.Size() == 0 ||
		olds.live.Contains(name) || olds.dead.Contains(name) {
		return
	}
	e.L.Warn(
		"an old data file that no record names stays on the disk",
		zap.String("file", name),
		zap.Int64("size", info.Size()),
	)
}

// sweepDirs runs orphansOf on each channel directory of a key that unread does not
// hold, and returns the directories that an old delete renamed and the copies of old
// truncates.
func (e *engine) sweepDirs(
	keys []ChannelKey,
	unread set.Set[ChannelKey],
	named map[uint64]int64,
	checked set.Set[uint64],
	olds oldNames,
) (detached, copies []string, err error) {
	infos, err := e.fs.List("")
	if err != nil {
		return nil, nil, err
	}
	for _, info := range infos {
		if !info.IsDir() {
			continue
		}
		if strings.Contains(info.Name(), deletedDirInfix) {
			detached = append(detached, info.Name())
			continue
		}
		key, ok := names.ParseDir(info.Name())
		if !ok || unread.Contains(key) {
			continue
		}
		_, stored := slices.BinarySearch(keys, key)
		if copies, err = e.orphansOf(
			key,
			stored,
			named,
			checked,
			olds,
			copies,
		); err != nil {
			return nil, nil, err
		}
	}
	return detached, copies, nil
}

// removeOld removes the copies of old truncates and the directories that an old delete
// renamed, unless the open converted.
func (e *engine) removeOld(copies, detached []string) error {
	if e.converted {
		return nil
	}
	if err := e.removeCopies(copies); err != nil {
		return err
	}
	if len(detached) == 0 {
		return nil
	}
	for _, name := range detached {
		if err := e.fs.Remove(name); err != nil {
			return err
		}
	}
	return e.fs.SyncDir("")
}

// storedKeys returns the keys of the channels of snapshot.
func storedKeys(snapshot *state.Snapshot) set.Set[ChannelKey] {
	keys := set.New[ChannelKey]()
	for _, ch := range snapshot.Channels {
		keys.Add(ch.Key)
	}
	return keys
}

// scanSegments calls f with each live record of keys, which rise, in one load. A switch
// can move a record from the head to a part between loads. For a part that it cannot
// read, it sends the error to the error handler and calls unread with the loaded
// Channels of keys, while the parts that they name stay. It can call f with some
// records of that part first.
func (e *engine) scanSegments(
	keys []ChannelKey,
	f func(key ChannelKey, record state.Segment),
	unread func(p state.Part, chs []*state.Channel),
) error {
	// The registered count keeps the parts that the load names.
	count := e.register()
	defer e.unregister(count)
	chs := make([]*state.Channel, len(keys))
	e.state.Load(keys, chs)
	var parts []state.Part
	for _, ch := range chs {
		if ch == nil {
			continue
		}
		for seg := range ch.All() {
			if seg.Part == 0 {
				f(ch.Key, *seg)
			}
		}
		if ch.Oldest != 0 {
			parts = ch.Parts
		}
	}
	for _, p := range parts {
		err := scanPart(e.ckpt.Cache(), p, keys, chs, f)
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrPartReadFailed) {
			return err
		}
		e.errorHandler(err)
		unread(p, chs)
	}
	return nil
}

// scanPart calls f with each live record of p, a part, of keys, in rising order, whose
// loaded Channels chs hold.
func scanPart(
	c *checkpoint.Cache,
	p state.Part,
	keys []ChannelKey,
	chs []*state.Channel,
	f func(key ChannelKey, record state.Segment),
) error {
	return c.Scan(p, killsIn(p, keys, chs), f)
}

// killsIn returns the kills lookup of Scan and Salvage for the part p: the kills of
// the channel of chs at the position of a key in keys, and false for a key whose
// channel cannot hold a live record of p.
func killsIn(
	p state.Part,
	keys []ChannelKey,
	chs []*state.Channel,
) func(key ChannelKey) ([]state.Kill, bool) {
	return func(key ChannelKey) ([]state.Kill, bool) {
		i, ok := slices.BinarySearch(keys, key)
		if !ok || !mayHold(p, chs[i]) {
			return nil, false
		}
		return chs[i].Kills, true
	}
}

// mayHold reports whether p can hold a live record of the key of ch.
func mayHold(p state.Part, ch *state.Channel) bool {
	return ch != nil && ch.Oldest != 0 && ch.Oldest <= p.ID && p.ID <= ch.Newest
}

// orphansOf runs the orphan pass in the directory of key. It removes each segment file
// that named does not name, and each check file of a segment that checked does not
// hold. It cuts each other segment file to the size that named gives its identity.
// stored is true when the head or a part holds a segment of key. The conversion skipped
// the directory of any other key, or found no sample in it, so the pass changes no
// leftover there, and only the open that converts logs them. With
// WithVersion0Rewritable, it logs each old data file that olds does not hold. It
// returns copies with the copies of old truncates in the directory added.
func (e *engine) orphansOf(
	key ChannelKey,
	stored bool,
	named map[uint64]int64,
	checked set.Set[uint64],
	olds oldNames,
	copies []string,
) ([]string, error) {
	dir := names.Dir(key)
	infos, err := e.fs.List(dir)
	if err != nil {
		return nil, err
	}
	changed := false
	for _, info := range infos {
		name := dir + "/" + info.Name()
		if stored || e.converted {
			switch {
			case strings.HasSuffix(name, truncatedTmpSuffix):
				copies = append(copies, name)
			case strings.HasSuffix(name, convert.TempSuffix),
				strings.HasSuffix(name, convert.GCSuffix):
				changed = e.oldCompaction(name, infos, olds) || changed
			}
		}
		if !names.IsSegmentOrCheck(name) {
			if stored && !e.converted && e.rewritesOld {
				e.warnUnnamed(name, info, olds)
			}
			continue
		}
		removed, err := e.trimOrphan(name, info, named, checked)
		if err != nil {
			return nil, err
		}
		changed = changed || removed
	}
	if changed {
		if err = e.fs.SyncDir(dir); err != nil {
			return nil, err
		}
	}
	return copies, nil
}

// trimOrphan removes the segment or check file name, which info describes, when neither
// named nor checked holds it, and reports whether it did. It cuts a segment file that
// it keeps to the size that named gives its identity.
func (e *engine) trimOrphan(
	name string,
	info os.FileInfo,
	named map[uint64]int64,
	checked set.Set[uint64],
) (removed bool, err error) {
	id, ok := names.ParseNumber(info.Name(), ".chk")
	if ok && checked.Contains(id) {
		return false, nil
	}
	id, ok = names.ParseNumber(info.Name(), ".seg")
	end, live := named[id]
	if !ok || !live {
		// No read opens a file that neither the state nor a part names, so no read
		// handle needs a close first.
		if err = e.fs.Remove(name); err != nil {
			return false, err
		}
		return true, nil
	}
	if info.Size() > end {
		return false, e.cut(name, end)
	}
	return false, nil
}

// deletedDirInfix marks a channel directory that a delete of an older Core renamed and
// that waits for removal.
const deletedDirInfix = "-DELETE-"

// truncatedTmpSuffix is the suffix of the copy of the bytes that an old truncate cuts,
// which it renames once whole. The data file still holds those bytes.
const truncatedTmpSuffix = ".truncated.tmp"

// removeCopies removes copies, the copies of old truncates that orphansOf found, and
// syncs the directory of each.
func (e *engine) removeCopies(copies []string) error {
	for i, name := range copies {
		if err := e.fs.Remove(name); err != nil {
			return err
		}
		dir := path.Dir(name)
		if i+1 < len(copies) && path.Dir(copies[i+1]) == dir {
			continue
		}
		if err := e.fs.SyncDir(dir); err != nil {
			return err
		}
	}
	return nil
}

// oldCompaction handles name, a file of an old compaction among infos, the files of its
// directory. The open that converts logs it. Any other open moves N.domain_temp to
// N.domain when N.domain is missing and a live segment names it, and reports whether it
// did.
func (e *engine) oldCompaction(
	name string,
	infos []xfs.FileInfo,
	olds oldNames,
) bool {
	old, temp := strings.CutSuffix(name, convert.TempSuffix)
	read := temp && olds.live.Contains(old) &&
		!slices.ContainsFunc(infos, func(info xfs.FileInfo) bool {
			return info.Name() == path.Base(old)
		})
	if e.converted {
		e.L.Warn(
			"kept a file of an old compaction, which can hold the bytes of an old "+
				"data file",
			zap.String("file", name),
			zap.Bool("read", read),
		)
		return false
	}
	if !read {
		return false
	}
	// A reader can hold the file open, and Windows then refuses the rename. OldFS finds
	// the file under either name, and the next open tries again.
	if err := e.fs.Rename(name, old); err != nil {
		e.L.Warn(
			"failed to move the file that the conversion read for a missing old data "+
				"file into place",
			zap.String("file", name),
			zap.Error(err),
		)
		return false
	}
	e.L.Info(
		"moved the file that the conversion read for a missing old data file into "+
			"place",
		zap.String("file", name),
		zap.String("to", old),
	)
	return true
}

// cut cuts the file name to size. The bytes past the committed length of a segment are
// never data, so the cut needs no sync.
func (e *engine) cut(name string, size int64) error {
	f, err := e.fs.Open(name, os.O_RDWR)
	if err != nil {
		return err
	}
	return errors.Join(f.Truncate(size), f.Close())
}

// nextPointer returns the first pointer of key in time that ends at or after from, of
// those that readers see, with its segment, and false when there is none. It reads the
// parts of key only when one can hold a sample at or after from.
func (e *engine) nextPointer(
	key ChannelKey,
	from telem.TimeStamp,
) (state.Ref, bool, error) {
	ch := e.state.Channel(key)
	if ch == nil || ch.Last() < from {
		return state.Ref{}, false, nil
	}
	if ch.PartedLast < from {
		next, ok := nextHeld(ch, from)
		return next, ok, nil
	}
	count := e.register()
	defer e.unregister(count)
	_, next, ok, err := e.loadNext(key, from)
	return next, ok, err
}

// partAfter confirms a possible backfill against parts alone. A failed read goes to the
// error handler and leaves the change possible.
func (e *engine) partAfter(key ChannelKey, from telem.TimeStamp) bool {
	count := e.register()
	defer e.unregister(count)
	ch := e.loadChannel(key)
	if ch == nil || ch.Oldest == 0 || ch.PartedLast < from {
		return false
	}
	_, found, err := e.ckpt.Cache().Next(ch, from, state.Ref{})
	if err != nil {
		e.errorHandler(err)
		return true
	}
	return found
}

// The caller keeps a registered count until it finishes reading the parts of ch.
func (e *engine) loadChannel(key ChannelKey) *state.Channel {
	var chs [1]*state.Channel
	e.state.Load([]ChannelKey{key}, chs[:])
	return chs[0]
}

// loadNext searches both the retained pointers and the parts under the caller's count.
func (e *engine) loadNext(
	key ChannelKey,
	from telem.TimeStamp,
) (*state.Channel, state.Ref, bool, error) {
	ch := e.loadChannel(key)
	if ch == nil || ch.Last() < from {
		return ch, state.Ref{}, false, nil
	}
	next, found := nextHeld(ch, from)
	if ch.Oldest == 0 || ch.PartedLast < from {
		return ch, next, found, nil
	}
	next, found, err := e.ckpt.Cache().Next(ch, from, next)
	if err != nil {
		return nil, state.Ref{}, false, err
	}
	return ch, next, found, nil
}

// nextHeld returns the pointer that nextPointer returns, of those of the segments that
// the state holds in ch.
func nextHeld(ch *state.Channel, from telem.TimeStamp) (state.Ref, bool) {
	r, ok := ch.At(ch.SearchGE(from))
	if !ok {
		return state.Ref{}, false
	}
	return state.Ref{Segment: *r.Segment, Pointer: r.Pointer}, true
}
