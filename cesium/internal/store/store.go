// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package store holds one live database: its state, its logs and heads, and the files
// that a read still uses.
package store

import (
	"context"
	"os"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/files"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/recovery"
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
	// StampSize is the stream bytes of one stamp of a clock.
	StampSize = 8
)

// Engine is the pointer log layout of a DB: the state owner, the log owner, the
// checkpointer, and the budget of the segment file handles.
type Engine struct {
	alamos.Instrumentation
	// ErrorHandler gets each error that the engine survives and no call returns.
	ErrorHandler func(error)
	// clearHandler gets the marker of each fault of ErrorHandler that cleared.
	clearHandler func(error)
	// clearDue reports whether the next head that commits calls clearHandler: the first
	// head of an Open, since an earlier one may have failed a head write, and the first
	// after each failed head write.
	clearDue atomic.Bool
	FS       xfs.FS
	Clock    xtime.Clock
	Exec     func(f func())
	// steps runs each step of the owners, or is nil to run them on their own
	// goroutines.
	steps func(f func())
	State *state.State
	Log   *log.Log
	Ckpt  *checkpoint.Owner
	// Files opens the segment files.
	Files *files.Files
	// links are the replayed Commits that a repair of a torn tail reads. Only recovery
	// writes them.
	links commitLinks
	// Rewrites wakes the compactor.
	Rewrites rewriteSignal
	// rewritesOld is true with WithVersion0Rewritable.
	rewritesOld bool
	// Reserve is the delete reserve of the log.
	Reserve int64
	// EntryLimit is the size of the records since the last sync at which a commit
	// queues its entry and signals SyncDue, so that each entry fits in one log frame
	// and one log file.
	EntryLimit int64
	// partSize is the size of the sealed segment records in a head at which a switch
	// moves them to a part, or zero for the default of the checkpoint owner.
	partSize int
	// switched is the generation of a log that recovery made live, or zero, and
	// switchedHead is the state before the first entry of that log, until Run gives it
	// to the checkpointer to write as the head of the log.
	switched     uint64
	switchedHead *state.Snapshot
	// pending is the recovery entry that the log refused, or nil once it is durable.
	pending atomic.Pointer[pendingRestart]
	// orphanHead is the state that recovery replayed, until the orphan pass ends. The
	// pass keeps the files that it names, also those that a later repair drops.
	orphanHead *state.Snapshot
	// Opened is the identity, and what the open did.
	Opened Identity
	// Ready is closed once the orphan pass is done. A writer waits for it before its
	// first segment file write, new or taken over, so it never writes to a file that
	// the pass cuts. Delete waits for it before it logs its intents, and
	// DeleteTimeRange before it logs a Tombstone.
	Ready chan struct{}
	// Unstored gives out the alignment numbers of unstored writers, from the
	// telem.LeadingDomainAt of the time of the open.
	Unstored *telem.AlignmentCounter
	// stored holds the keys that held a segment when recovery ended.
	stored set.Set[channel.Key]
	// Cover holds the dead segments until their files may go.
	Cover cover
	// Keys holds the keys that a call may not use, and the recorded clocks.
	Keys keys
	// deletes asks Run to remove the files of the keys with a live delete intent.
	deletes chan struct{}
	// Appends tracks active seeks, reads, writer syncs, writer closes, and range
	// deletes, which the stop of Run waits for. After the stop starts, a writer closes
	// only its own files.
	Appends *AppendGate
	// drained closes once Appends drained in the stop of Run. The state stops after it.
	drained chan struct{}
	// logStopped closes once the log stops in the stop of Run. The checkpointer stops
	// after it.
	logStopped chan struct{}
}

// EngineConfig configures the engine of a DB.
type EngineConfig struct {
	recovery.RootConfig
	alamos.Instrumentation
	// ErrorHandler receives each error that no call returns.
	ErrorHandler func(error)
	// ClearHandler receives the marker of each kind of fault that cleared.
	ClearHandler func(error)
	// PartSize is the size of the sealed segment records in a head at which a switch
	// moves them to a part, or zero for the default of the checkpoint owner.
	PartSize int64
	// ReadsChecked makes each data read of the pointer log check its blocks.
	ReadsChecked bool
}

// converter converts the old layout of the root into segments of database db, each of
// at most pointers pointers. It returns their state, and the old files and channel
// directories that it left unread.
type converter func(db uint64, pointers int) (*state.Snapshot, []UnreadFile, error)

// OpenEngine recovers the database of the root of cfg, or makes a new one, with convert
// when the root holds the old layout. It returns the recovered state.
func OpenEngine(
	cfg *EngineConfig,
	convert converter,
) (*Engine, *state.Snapshot, error) {
	r := &recovery.Recovery{FS: cfg.FS, LogSize: cfg.LogFileSize, Held: cfg.Identity}
	old, err := r.List()
	if err != nil {
		return nil, nil, err
	}
	// PickHead removes each head that is not complete, and such a head can be all that
	// shows that its log is lost.
	if err = r.CheckLogs(); err != nil {
		return nil, nil, err
	}
	snapshot, err := r.PickHead()
	if err != nil {
		return nil, nil, err
	}
	e := newEngine(cfg)
	bounds := state.Bounds{Length: int64(cfg.FileSize)}.OrDefault()
	created := snapshot == nil
	if created {
		if err = r.Create(&cfg.RootConfig); err != nil {
			return nil, nil, err
		}
		snapshot = &state.Snapshot{}
	}
	if created && old {
		snapshot, e.Opened.Unread, err = convert(r.DB, bounds.Pointers)
		if err != nil {
			return nil, nil, err
		}
	}
	e.Opened.DB, e.Opened.Converted = r.DB, created && old
	e.stored = storedKeys(snapshot)
	// A head whose sealed segment records pass the part size, such as the head of a
	// conversion, asks for a switch, which moves them to a part.
	sealedSize, oversized := checkpoint.Oversized(snapshot, e.partSize)
	if err = e.openState(&cfg.RootConfig, r, snapshot, bounds); err != nil {
		return nil, nil, err
	}
	// A conversion whose state breaks a rule leaves the root to the old layout, so
	// head 1 commits only once its state loads.
	if created {
		if err = r.Commit(&cfg.RootConfig, snapshot); err != nil {
			return nil, nil, err
		}
	}
	e.Files, err = files.New(cfg.FS, r.DB, cfg.Executor, cfg.ReadsChecked)
	if err != nil {
		return nil, nil, err
	}
	if err = e.recover(r); err != nil {
		return nil, nil, err
	}
	// A pending repair has no log yet, so the next switch moves them.
	if oversized && e.restartError() == nil {
		restart := e.askSwitch()
		cfg.L.Info(
			"asked for a switch that moves the sealed segment records of the head to a "+
				"part",
			zap.Uint64("head", r.Head.Generation),
			zap.Int("sealed_size", sealedSize),
			zap.Bool("restart", restart),
		)
	}
	// Readers see the recovered state before Run.
	e.orphanHead = e.State.EndReplay()
	return e, e.orphanHead, nil
}

// newEngine returns an engine of cfg with no state.
func newEngine(cfg *EngineConfig) *Engine {
	unstored := telem.LeadingDomainAt(telem.NewTimeStamp(cfg.Clock.Now()))
	return &Engine{
		Instrumentation: cfg.Instrumentation,
		ErrorHandler:    cfg.ErrorHandler,
		clearHandler:    cfg.ClearHandler,
		FS:              cfg.FS,
		Clock:           cfg.Clock,
		partSize:        int(cfg.PartSize),
		Exec:            cfg.Executor,
		steps:           cfg.Steps,
		Ready:           make(chan struct{}),
		deletes:         make(chan struct{}, 1),
		Unstored:        telem.NewAlignmentCounter(unstored),
		Reserve:         cfg.LogDeleteReserve,
		EntryLimit:      log.EntryLimitAt(cfg.LogDeleteReserve),
		Cover:           newCover(),
		Keys:            newKeys(),
		Rewrites:        newRewriteSignal(),
		rewritesOld:     cfg.Version0Room != nil,
		Appends:         newAppendGate(),
		drained:         make(chan struct{}),
		logStopped:      make(chan struct{}),
	}
}

// openState opens the state of e on snapshot, the state of the head that r picked.
func (e *Engine) openState(
	root *recovery.RootConfig,
	r *recovery.Recovery,
	snapshot *state.Snapshot,
	bounds state.Bounds,
) error {
	cfg := recovery.StateConfig(root)
	cfg.Append, cfg.OnHead, cfg.OnDead = e.append, e.onHead, e.pushDead
	cfg.Preload, cfg.Bounds, cfg.After = e.preload, bounds, e.drained
	cfg.Generation, cfg.Parts = r.Head.Generation, r.Parts.Parts()
	var err error
	e.State, err = state.Open(cfg, snapshot)
	return err
}

// recover replays the log, and makes a first frame durable before any segment can
// change. After an unclean stop, the frame holds the repairs of the short tails and a
// Restart. After a clean stop, it is a plain mark, so that the next Open checks the
// tails when a writer tore a shared disk block before its first entry.
func (e *Engine) recover(r *recovery.Recovery) (err error) {
	// The replay reads parts through the cache of the checkpoint owner, so the owner
	// comes before the log that it calls.
	if e.Ckpt, err = checkpoint.New(checkpoint.Config{
		FS:      e.FS,
		DB:      r.DB,
		LogSize: r.LogSize,
		OnPrepared: func(next uint64, failed error) {
			e.Log.Prepared(next, failed)
		},
		OnFailed:       e.checkpointFault,
		Executor:       e.steps,
		SwitchInterval: logSwitchInterval,
		Clock:          e.Clock,
		Switch:         func() { e.Log.Switch() },
		Parts:          r.Parts,
		PartSize:       e.partSize,
		Live:           r.Head.Generation,
		After:          e.logStopped,
		OnParted:       e.parted,
	}); err != nil {
		return err
	}
	e.clearDue.Store(true)
	e.links.begin(e.State.Unsealed())
	if err = r.Replay(e.replay); err != nil {
		return err
	}
	e.links.end(e.State.Unsealed())
	if err = r.Rewrite(); err != nil {
		return err
	}
	if r.Fresh {
		return e.resume(r)
	}
	var (
		checks  Tails
		records []log.Record
	)
	if !r.Clean || r.FrameStart()+log.FrameHeaderSize > r.Size {
		checks = e.scanTails()
		if len(checks.damaged) > 0 {
			records = e.repairTails(e.State.ReplaySnapshot(), &checks)
		}
		records = append(records, &log.Restart{})
	}
	if err = r.Restart(records); err != nil {
		checks.report(e, nil)
		r.Buf, r.Last, r.Following = nil, nil, nil
		r.Dec = log.Decoder{}
		e.deferRestart(pendingRestart{r: r, records: records, causes: checks.errs}, err)
		return nil
	}
	if r.Switched {
		e.switched, e.switchedHead = r.Gen, e.State.ReplaySwitch(r.Gen)
	}
	if len(records) > 0 {
		if err = e.State.Replay(r.Pos.Sequence-1, records); err != nil {
			return err
		}
		checks.report(e, records)
	}
	return e.resume(r)
}

func (e *Engine) resume(r *recovery.Recovery) (err error) {
	cfg := log.Config{
		FS:            e.FS,
		Executor:      e.steps,
		OnDurable:     e.durable,
		OnRefused:     e.refused,
		OnCovered:     e.covered,
		OnFailed:      e.logFailed,
		Prepare:       e.prepare,
		OnSwitched:    e.switchedTo,
		DB:            r.DB,
		Generation:    r.Gen,
		Sequence:      r.First,
		DeleteReserve: e.Reserve,
		After:         e.State.Done(),
	}
	if r.Fresh {
		e.Log, err = log.Start(cfg)
	} else {
		e.Log, err = log.Resume(cfg, r.Pos)
	}
	return err
}

// askSwitch asks the log for a switch and returns at once, so that a switch that cannot
// run does not keep the database from opening. The log switches only once it holds an
// entry, so askSwitch first logs a Restart, and returns true, when no segment is open.
// With an open segment, the first write starts the switch: a writer can take over an
// open segment, and a Restart would seal it.
func (e *Engine) askSwitch() bool {
	open := false
	for range e.State.Unsealed() {
		open = true
		break
	}
	if !open {
		var entry log.Entry
		entry.Add(&log.Restart{})
		e.Log.Append(&entry)
	}
	e.Log.Switch()
	return !open
}

// checkpointFault hands err, the fault of the switch of a head, to the error handler,
// and makes a clear due after a failed head write.
func (e *Engine) checkpointFault(_ uint64, err error) {
	if errors.Is(err, checkpoint.ErrWriteFailed) {
		e.clearDue.Store(true)
	}
	e.ErrorHandler(err)
}

// checkpointed hands ErrCheckpointFailed to the clear handler when a clear is due.
func (e *Engine) checkpointed() {
	if e.clearDue.Swap(false) {
		e.clearHandler(checkpoint.ErrWriteFailed)
	}
}

// parted hands the state what a head holds: the tags of the records in its parts, the
// part range of each key, its parts, and the kills that it carries. As the state
// publishes them, cover takes the parts that the head dropped, which reads registered
// before then may still use. The checkpoint owner calls it at each head that commits,
// so it also calls checkpointed.
func (e *Engine) parted(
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
		e.Cover.Lock()
		for _, id := range dropped {
			e.Cover.parts = append(e.Cover.parts, retired{id: id, count: count})
		}
		free := e.free()
		e.Cover.Unlock()
		e.unlinkLater(free)
	}
	if err := e.State.Parted(
		generation,
		tags,
		ranges,
		parts,
		carried,
		retire,
	); err != nil && !e.Appends.ClosingStarted() {
		e.ErrorHandler(errors.Wrap(err, "state refused what a head holds"))
	}
}

// Pending recovery admits readers of the replayed state. Run starts no owners
// until the first entry is durable, so no later entry or mark can pass it.
type pendingRestart struct {
	r       *recovery.Recovery
	records []log.Record
	causes  []error
	err     error
}

// deferRestart reports err and refuses writes with it until a retry of p succeeds. It
// does nothing when err repeats the refusal of p, so each refusal is reported once.
func (e *Engine) deferRestart(p pendingRestart, err error) {
	err = errors.Wrap(err, "segment repair pending, writes disabled")
	if p.err != nil && p.err.Error() == err.Error() {
		return
	}
	p.err = err
	e.pending.Store(&p)
	e.ErrorHandler(errors.Join(p.err, errors.Join(p.causes...)))
}

func (e *Engine) restartError() error {
	if p := e.pending.Load(); p != nil {
		return p.err
	}
	return nil
}

func (e *Engine) waitRestart(ctx context.Context, err error) bool {
	if errors.Is(err, log.ErrSyncFailed) || errors.Is(err, recovery.ErrRestartSize) {
		<-ctx.Done()
		return false
	}
	wake := make(chan struct{})
	timer := e.Clock.RunAt(
		e.Clock.Now().Add(restartRetryInterval),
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

func (e *Engine) retryRestart(ctx context.Context) error {
	for ctx.Err() == nil && e.waitRestart(ctx, e.restartError()) {
		p := e.pending.Load()
		if err := p.r.Restart(p.records); err != nil {
			e.deferRestart(*p, err)
			continue
		}
		if p.r.Switched {
			e.switched, e.switchedHead = p.r.Gen, e.State.ReplaySwitch(p.r.Gen)
		}
		if len(p.records) > 0 {
			if err := e.State.FinishRestart(p.r.Pos.Sequence-1, p.records); err != nil {
				return err
			}
		}
		if len(p.records) > 1 {
			checks := Tails{errs: p.causes}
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

func (e *Engine) append(entry *log.Entry) { e.Log.Append(entry) }

// durable hands a durable entry to the state, tells Rewrites which records a delete
// changed, and signals it for a record that may make a candidate. A refusal fails the
// state, whose later calls return the error, so the hook only hands it to the error
// handler. Once the stop of Run starts, the state stops before the log and Run returns
// its error, so the hooks of the log hand no error of the state to the error handler.
func (e *Engine) durable(sequence uint64, records []log.Record) {
	if err := e.State.Durable(sequence, records); err != nil &&
		!e.Appends.ClosingStarted() {
		e.ErrorHandler(
			errors.Wrapf(err, "state refused the durable log entry %d", sequence),
		)
	}
	rewrites := false
	for _, r := range records {
		switch r := r.(type) {
		case *log.Tombstone:
			rewrites = true
			e.Rewrites.Change(r.Key, telem.TimeRange{
				Start: telem.TimeStamp(r.Start),
				End:   telem.TimeStamp(r.End),
			})
		case *log.Seal:
			rewrites = true
		}
	}
	if rewrites {
		e.Rewrites.Signal()
	}
}

// logFailed hands the fault that fails the log to the error handler, since no write is
// durable after it until a restart. Once the stop of Run starts, Run returns the fault
// instead.
func (e *Engine) logFailed(err error) {
	if e.Appends.ClosingStarted() {
		return
	}
	msg := "the log failed, and no write is durable until the next Open"
	if errors.Is(err, log.ErrSyncFailed) {
		msg = "the log failed a sync, and no write is durable until the next Open"
	}
	e.ErrorHandler(errors.Wrap(err, msg))
}

// refused hands an entry that the log refused to the state. The state fails the
// requests that wait for it, and returns no error of its own.
func (e *Engine) refused(records []log.Record, err error) {
	if stateErr := e.State.Refused(records, err); stateErr != nil &&
		!e.Appends.ClosingStarted() {
		e.ErrorHandler(errors.Wrap(stateErr, "state failed a refused log entry"))
	}
}

func (e *Engine) prepare(next uint64) { e.Ckpt.Prepare(next) }

// switchedTo hands a switch of the log to the state, which takes the snapshot of the
// head there. The state fails itself on an error, and its later calls return it.
func (e *Engine) switchedTo(generation uint64) {
	if err := e.State.Switch(generation); err != nil && !e.Appends.ClosingStarted() {
		e.ErrorHandler(
			errors.Wrapf(err, "state failed the switch to log %d", generation),
		)
	}
}

func (e *Engine) onHead(
	generation uint64,
	s *state.Snapshot,
) {
	e.Ckpt.Head(generation, s)
}

// AskDelete asks Run to remove the files of the deleted keys, and returns at once.
func (e *Engine) AskDelete() {
	select {
	case e.deletes <- struct{}{}:
	default:
	}
}

// Background is the work that the caller of Run gives it.
type Background struct {
	// Segment gets each segment that the orphan pass finds, before Start.
	Segment func(channel.Key, state.Segment)
	// Start starts the work once the orphan pass is done, which would remove a file in
	// progress. The work ends with ctx, and the returned wait waits for that end.
	Start func(ctx context.Context) (wait func())
	// RemoveDeleted removes the files of the deleted keys.
	RemoveDeleted func(ctx context.Context)
}

// Run runs the owners until ctx is done or an owner fails, then stops them in order. It
// runs the orphan pass first, then starts work, and removes the files of the deleted
// keys for each ask of AskDelete.
//
// The stop first waits for work to end. It then waits for the writer syncs, writer
// closes, and range deletes in progress, then stops the state, so no Seal reaches the
// log after it stops, then the log, so that its queued entries and its mark reach the
// file, then the checkpointer. It then stops cover from removing files, and waits for
// the unlinks in flight, so no file goes after Run returns. The next Open removes the
// files that a read still held.
func (e *Engine) Run(ctx context.Context, work Background) error {
	count := e.Register()
	if e.pending.Load() != nil {
		if err := e.retryRestart(ctx); err != nil || e.pending.Load() != nil {
			e.Appends.close()
			e.orphanHead = nil
			e.Unregister(count)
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
		e.Appends.close()
		close(e.drained)
		return nil
	})
	g.Go(func() error {
		stateErr = e.State.Run(ctx)
		return stateErr
	})
	g.Go(func() error {
		defer close(e.logStopped)
		logErr = e.Log.Run(ctx)
		return logErr
	})
	g.Go(func() error {
		e.Ckpt.Run(ctx)
		return nil
	})
	e.orphanPass(work.Segment)
	e.Unregister(count)
	close(e.Ready)
	wait := work.Start(ctx)
	e.serve(ctx, work.RemoveDeleted)
	wait()
	close(served)
	if waitErr := g.Wait(); invariants.Enabled && waitErr != nil &&
		stateErr == nil && logErr == nil {
		panic(
			errors.Wrap(waitErr, "cesium: an owner group error that no owner returned"),
		)
	}
	return e.finish(errors.Join(logErr, stateErr))
}

// ExecWait runs job on the executor, and returns its error once it ends. No job may
// call it, since the executor can run one job at a time.
func (e *Engine) ExecWait(job func() error) error {
	done := make(chan error, 1)
	e.Exec(func() { done <- job() })
	return <-done
}

// orphanPass runs the orphan pass on the executor, and gives segment each segment that
// it finds. It reports a failed pass to the error handler.
func (e *Engine) orphanPass(segment func(channel.Key, state.Segment)) {
	if err := e.ExecWait(func() error {
		return e.orphans(e.orphanHead, segment)
	}); err != nil {
		e.ErrorHandler(errors.Mark(errors.Wrap(
			err,
			"the orphan pass failed, and the next start runs it again",
		), checkpoint.ErrCleanFailed))
	}
	e.orphanHead = nil
}

func (e *Engine) finish(err error) error {
	e.Cover.Lock()
	e.Cover.closed = true
	e.Cover.Unlock()
	e.Cover.waitAll()
	return errors.Join(err, e.Files.Close())
}

// serve calls RemoveDeleted each time AskDelete asks, until ctx is done.
func (e *Engine) serve(ctx context.Context, removeDeleted func(context.Context)) {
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
func (e *Engine) replay(sequence uint64, records []log.Record) error {
	for _, r := range records {
		switch r := r.(type) {
		case *log.Create:
			e.stored.Add(r.Key)
		case *log.Drop:
			e.stored.Remove(r.Key)
		}
		e.links.replay(r)
	}
	err := e.State.Replay(sequence, records)
	if !errors.Is(err, checkpoint.ErrPartReadFailed) {
		return err
	}
	checks, replaces := true, false
	for _, r := range records {
		if _, ok := r.(*log.Check); !ok {
			checks = false
		}
		if r, ok := r.(*log.Replace); ok {
			e.State.Gone(r.Old)
			replaces = true
		}
	}
	if replaces {
		e.ErrorHandler(errors.Wrapf(
			err,
			"the replay of entry %d ended the record of a copied segment unread",
			sequence,
		))
		return e.State.Replay(sequence, records)
	}
	if !checks {
		return err
	}
	e.ErrorHandler(errors.Wrapf(
		err,
		"the replay skipped the Checks of entry %d, whose segments stay unchecked",
		sequence,
	))
	return e.State.Replay(sequence, nil)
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
func (e *Engine) orphans(
	snapshot *state.Snapshot,
	each func(key channel.Key, seg state.Segment),
) error {
	named := make(map[uint64]int64)
	checked := set.New[uint64]()
	keep := func(key channel.Key, seg state.Segment) {
		com := e.Files.Committed(key, seg)
		named[seg.ID] = max(named[seg.ID], com.FileOffset(com.Length))
	}
	files := make(map[OldFile]int)
	olds := oldNames{live: set.New[string](), dead: e.deadOldNames()}
	name := func(key channel.Key, seg state.Segment) {
		each(key, seg)
		if seg.Checked {
			checked.Add(seg.ID)
		}
		if seg.File != 0 {
			files[OldFile{Key: key, N: seg.File}]++
			olds.live.Add(names.Data(key, seg.ID, seg.File))
			return
		}
		keep(key, seg)
	}
	// A read registered before a repair at Run can use a segment of snapshot that the
	// repair took out. Cover removes its file once no such read remains.
	keys := make([]channel.Key, len(snapshot.Channels))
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
	unread := set.New[channel.Key]()
	if err := e.ScanSegments(keys, name, func(p state.Part, chs []*state.Channel) {
		for i, ch := range chs {
			if ch.MayHold(p.ID) {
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
func (e *Engine) deadOldNames() set.Set[string] {
	dead := set.New[string]()
	e.Cover.Lock()
	defer e.Cover.Unlock()
	for _, d := range e.Cover.dead {
		if d.File != 0 {
			dead.Add(names.Data(d.Key, d.Segment, d.File))
		}
	}
	return dead
}

// warnUnnamed logs info, the file name, when it is an old data file with bytes that
// olds does not hold. No later open removes it.
func (e *Engine) warnUnnamed(name string, info xfs.FileInfo, olds oldNames) {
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
func (e *Engine) sweepDirs(
	keys []channel.Key,
	unread set.Set[channel.Key],
	named map[uint64]int64,
	checked set.Set[uint64],
	olds oldNames,
) (detached, copies []string, err error) {
	infos, err := e.FS.List("")
	if err != nil {
		return nil, nil, err
	}
	for _, info := range infos {
		if !info.IsDir() {
			continue
		}
		if strings.Contains(info.Name(), DeletedDirInfix) {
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
func (e *Engine) removeOld(copies, detached []string) error {
	if e.Opened.Converted {
		return nil
	}
	if err := e.removeCopies(copies); err != nil {
		return err
	}
	if len(detached) == 0 {
		return nil
	}
	for _, name := range detached {
		if err := e.FS.Remove(name); err != nil {
			return err
		}
	}
	return e.FS.SyncDir("")
}

// storedKeys returns the keys of the channels of snapshot.
func storedKeys(snapshot *state.Snapshot) set.Set[channel.Key] {
	keys := set.New[channel.Key]()
	for _, ch := range snapshot.Channels {
		keys.Add(ch.Key)
	}
	return keys
}

// ScanSegments calls f with each live record of keys, which rise, in one load. A switch
// can move a record from the head to a part between loads. For a part that it cannot
// read, it sends the error to the error handler and calls unread with the loaded
// Channels of keys, while the parts that they name stay. It can call f with some
// records of that part first.
func (e *Engine) ScanSegments(
	keys []channel.Key,
	f func(key channel.Key, record state.Segment),
	unread func(p state.Part, chs []*state.Channel),
) error {
	// The registered count keeps the parts that the load names.
	count := e.Register()
	defer e.Unregister(count)
	chs := make([]*state.Channel, len(keys))
	e.State.Load(keys, chs)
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
		err := e.Ckpt.Cache().Scan(p, checkpoint.KillsIn(p, keys, chs), f)
		if err == nil {
			continue
		}
		if !errors.Is(err, checkpoint.ErrPartReadFailed) {
			return err
		}
		e.ErrorHandler(err)
		unread(p, chs)
	}
	return nil
}

// orphansOf runs the orphan pass in the directory of key. It removes each segment file
// that named does not name, and each check file of a segment that checked does not
// hold. It cuts each other segment file to the size that named gives its identity.
// stored is true when the head or a part holds a segment of key. The conversion skipped
// the directory of any other key, or found no sample in it, so the pass changes no
// leftover there, and only the open that converts logs them. With
// WithVersion0Rewritable, it logs each old data file that olds does not hold. It
// returns copies with the copies of old truncates in the directory added.
func (e *Engine) orphansOf(
	key channel.Key,
	stored bool,
	named map[uint64]int64,
	checked set.Set[uint64],
	olds oldNames,
	copies []string,
) ([]string, error) {
	dir := names.Dir(key)
	infos, err := e.FS.List(dir)
	if err != nil {
		return nil, err
	}
	changed := false
	for _, info := range infos {
		name := dir + "/" + info.Name()
		if stored || e.Opened.Converted {
			switch {
			case strings.HasSuffix(name, truncatedTmpSuffix):
				copies = append(copies, name)
			case strings.HasSuffix(name, names.TempSuffix),
				strings.HasSuffix(name, names.GCSuffix):
				changed = e.oldCompaction(name, infos, olds) || changed
			}
		}
		if !names.IsSegmentOrCheck(name) {
			if stored && !e.Opened.Converted && e.rewritesOld {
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
		if err = e.FS.SyncDir(dir); err != nil {
			return nil, err
		}
	}
	return copies, nil
}

// trimOrphan removes the segment or check file name, which info describes, when neither
// named nor checked holds it, and reports whether it did. It cuts a segment file that
// it keeps to the size that named gives its identity.
func (e *Engine) trimOrphan(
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
		if err = e.FS.Remove(name); err != nil {
			return false, err
		}
		return true, nil
	}
	if info.Size() > end {
		return false, e.cut(name, end)
	}
	return false, nil
}

// DeletedDirInfix marks a channel directory that a delete of an older Core renamed and
// that waits for removal.
const DeletedDirInfix = "-DELETE-"

// truncatedTmpSuffix is the suffix of the copy of the bytes that an old truncate cuts,
// which it renames once whole. The data file still holds those bytes.
const truncatedTmpSuffix = ".truncated.tmp"

// removeCopies removes copies, the copies of old truncates that orphansOf found, and
// syncs the directory of each.
func (e *Engine) removeCopies(copies []string) error {
	for i, name := range copies {
		if err := e.FS.Remove(name); err != nil {
			return err
		}
		dir := path.Dir(name)
		if i+1 < len(copies) && path.Dir(copies[i+1]) == dir {
			continue
		}
		if err := e.FS.SyncDir(dir); err != nil {
			return err
		}
	}
	return nil
}

// oldCompaction handles name, a file of an old compaction among infos, the files of its
// directory. The open that converts logs it. Any other open moves N.domain_temp to
// N.domain when N.domain is missing and a live segment names it, and reports whether it
// did.
func (e *Engine) oldCompaction(
	name string,
	infos []xfs.FileInfo,
	olds oldNames,
) bool {
	old, temp := strings.CutSuffix(name, names.TempSuffix)
	read := temp && olds.live.Contains(old) &&
		!slices.ContainsFunc(infos, func(info xfs.FileInfo) bool {
			return info.Name() == path.Base(old)
		})
	if e.Opened.Converted {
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
	if err := e.FS.Rename(name, old); err != nil {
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
func (e *Engine) cut(name string, size int64) error {
	f, err := e.FS.Open(name, os.O_RDWR)
	if err != nil {
		return err
	}
	return errors.Join(f.Truncate(size), f.Close())
}

// NextPointer returns the first pointer of key in time that ends at or after from, of
// those that readers see, with its segment, and false when there is none. It reads the
// parts of key only when one can hold a sample at or after from.
func (e *Engine) NextPointer(
	key channel.Key,
	from telem.TimeStamp,
) (state.Ref, bool, error) {
	ch := e.State.Channel(key)
	if ch == nil || ch.Last() < from {
		return state.Ref{}, false, nil
	}
	if ch.PartedLast < from {
		next, ok := nextHeld(ch, from)
		return next, ok, nil
	}
	count := e.Register()
	defer e.Unregister(count)
	_, next, ok, err := e.loadNext(key, from)
	return next, ok, err
}

// PartAfter confirms a possible backfill against parts alone. A failed read goes to the
// error handler and leaves the change possible.
func (e *Engine) PartAfter(key channel.Key, from telem.TimeStamp) bool {
	count := e.Register()
	defer e.Unregister(count)
	ch := e.LoadChannel(key)
	if ch == nil || ch.Oldest == 0 || ch.PartedLast < from {
		return false
	}
	_, found, err := e.Ckpt.Cache().Next(ch, from, state.Ref{})
	if err != nil {
		e.ErrorHandler(err)
		return true
	}
	return found
}

// LoadChannel returns the channel ch of key in the state, or nil. The caller keeps a
// registered count until it finishes reading the parts of ch.
func (e *Engine) LoadChannel(key channel.Key) *state.Channel {
	var chs [1]*state.Channel
	e.State.Load([]channel.Key{key}, chs[:])
	return chs[0]
}

// loadNext searches both the retained pointers and the parts under the caller's count.
func (e *Engine) loadNext(
	key channel.Key,
	from telem.TimeStamp,
) (*state.Channel, state.Ref, bool, error) {
	ch := e.LoadChannel(key)
	if ch == nil || ch.Last() < from {
		return ch, state.Ref{}, false, nil
	}
	next, found := nextHeld(ch, from)
	if ch.Oldest == 0 || ch.PartedLast < from {
		return ch, next, found, nil
	}
	next, found, err := e.Ckpt.Cache().Next(ch, from, next)
	if err != nil {
		return nil, state.Ref{}, false, err
	}
	return ch, next, found, nil
}

// nextHeld returns the pointer that NextPointer returns, of those of the segments that
// the state holds in ch.
func nextHeld(ch *state.Channel, from telem.TimeStamp) (state.Ref, bool) {
	r, ok := ch.At(ch.SearchGE(from))
	if !ok {
		return state.Ref{}, false
	}
	return state.Ref{Segment: *r.Segment, Pointer: r.Pointer}, true
}

// CutAt returns the cut of pointer p of seg, a segment of key, at the sample at
// alignment at. stamp is the last kept stamp before a left cut, or the stamp of the
// sample at a right cut. buf is scratch space for a segment of a variable data type:
// CutAt gives it a block at the first one.
func (e *Engine) CutAt(
	rd *segment.Reader,
	buf *[]byte,
	key channel.Key,
	seg state.Segment,
	p state.Pointer,
	at telem.Alignment,
	stamp telem.TimeStamp,
) (*log.Cut, error) {
	k := at.SampleIndex() - p.Alignment.SampleIndex()
	dt := telem.DataTypeCode(seg.DataType).DataType()
	var offset uint32
	if dt.IsVariable() {
		if *buf == nil {
			*buf = make([]byte, segment.BlockSize)
		}
		edge := &state.Edge{Segment: seg, Pointer: p}
		var err error
		if offset, err = e.variableOffset(rd, *buf, key, edge, int(k)); err != nil {
			return nil, err
		}
	} else {
		offset = p.Offset + uint32(dt.Density().Size(int64(k)))
	}
	return &log.Cut{
		Segment:   seg.ID,
		Offset:    offset,
		Alignment: uint64(at),
		Stamp:     int64(stamp),
	}, nil
}

// variableOffset returns the stream offset of sample k of the pointer of edge, whose
// samples each hold a uint32 length and then that many bytes, through rd, with buf as
// scratch space. It reads the trailers of a few blocks, and in a version 0 segment,
// which has none, the pointer from its start to the sample.
func (e *Engine) variableOffset(
	rd *segment.Reader,
	buf []byte,
	key channel.Key,
	edge *state.Edge,
	k int,
) (uint32, error) {
	p := edge.Pointer
	com, err := e.Files.ReadCommitted(key, edge.Segment)
	if err != nil {
		return 0, err
	}
	h := e.Files.Open(key, edge.Segment)
	at, err := com.SeekFrom(rd, h, buf, int64(p.Offset), uint32(k))
	if err = errors.Join(err, h.Close()); err != nil {
		return 0, err
	}
	return uint32(at), nil
}

// ClosedError joins ErrDBClosed to err when the log closed before it took an entry.
func ClosedError(err error) error {
	if errors.Is(err, log.ErrClosed) {
		return errors.Join(err, ErrDBClosed)
	}
	return err
}
