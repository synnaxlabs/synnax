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
	"slices"
	"strconv"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// timeOfClock returns the clock of the sample of source at start, for the group at
// index i of an open: the clock of the visible pointer that holds it, or else the clock
// of the open writer that claims source at start. It refuses a source that is missing
// or that times itself, and a start that is not a sample of source. A source whose
// newest stored samples time themselves does not time itself at start when an open
// writer writes it there on another clock. It returns the restart error while recovery
// is pending, for an unstored writer too.
func (db *DB) timeOfClock(
	source ChannelKey,
	start telem.TimeStamp,
	i int,
) (ChannelKey, error) {
	refuse := func(err error) error {
		return validate.PathedError(err, "groups", strconv.Itoa(i), "time_of")
	}
	if err := db.restartError(); err != nil {
		return 0, err
	}
	db.mu.RLock()
	gone := db.mu.skippedDirs.Contains(source) || db.deleteRunning(source)
	var err error
	if gone {
		err = db.noChannelError(source)
	}
	db.mu.RUnlock()
	if err != nil {
		return 0, refuse(err)
	}
	timesItself, err := db.engine.storesOwnStamps(source)
	if err != nil {
		return 0, err
	}
	if timesItself {
		clock, err := db.engine.state.HolderClock(source, start, start)
		if err != nil {
			return 0, err
		}
		if clock != 0 && clock != source {
			return clock, nil
		}
		return 0, refuse(channel.Wrap(source, errors.Wrap(
			validate.ErrValidation,
			"the source of a group times itself",
		)))
	}
	r, _, found, spans, err := db.engine.sourceSample(source, start)
	if err != nil {
		return 0, err
	}
	if found {
		return r.Segment.Clock, nil
	}
	if !spans {
		clock, err := db.engine.state.HolderClock(source, start, start)
		if err != nil || clock != 0 {
			return clock, err
		}
	}
	return 0, refuse(channel.Wrap(source, ErrNoSampleAtStart))
}

// sourceDeleted returns errSourceDeleted for source when its delete has not finished,
// or when a Drop since drops took every segment of source.
func (db *DB) sourceDeleted(source ChannelKey, drops uint64) error {
	db.mu.RLock()
	running := db.deleteRunning(source)
	db.mu.RUnlock()
	if running || (db.engine.state.Drops() != drops && !db.engine.known(source)) {
		return channel.Wrap(source, errSourceDeleted)
	}
	return nil
}

// timeOfPlan is the placement of the checked frame of a writer with a source, which the
// prepare of a write makes. before is the placer before it, which a prepare that ends
// or starts again puts back. durable holds the pieces whose stamps a wait of an earlier
// prepare of the write found durable.
type timeOfPlan struct {
	made    bool
	before  placer
	pieces  []piece
	durable []piece
}

// planMoves places the checked frame of w, a writer with a source, before any writer
// of the frame writes. When the frame moves to another clock, it commits w, waits for
// the stamps of its commits and of the pieces on each clock that the frame leaves, and
// then for a sync of w in progress. The write then moves only onto clocks whose stamps
// are durable. A wait releases the lock, so the caller then prepares the write again.
func (w *logWriter) planMoves(ctx context.Context) error {
	if w.stamps == nil || w.stamps.source == 0 || w.in.n == 0 || w.in.held {
		return nil
	}
	w.unplan()
	w.plan.before = *w.stamps
	pieces, err := w.stamps.place(ctx, uint32(w.in.n))
	if err != nil {
		return err
	}
	w.plan.made, w.plan.pieces = true, append(w.plan.pieces[:0], pieces...)
	// left is the count of the pieces before the last move, or -1 with no move.
	left, clock := -1, w.clock
	for i, p := range pieces {
		if p.clock != clock {
			left, clock = i, p.clock
		}
	}
	if w.unstored || left < 0 {
		return nil
	}
	if _, _, err = w.commit(ctx, nil); err != nil {
		return err
	}
	// A take back while a wait releases the lock takes the commits of w, so the move
	// fails with it.
	taken := w.takeBacks
	if err = w.waitStamps(ctx, true); err != nil {
		return err
	}
	if err = w.waitPieces(ctx, pieces[:left]); err != nil {
		return err
	}
	// The move syncs w with the lock held, so a sync of w in progress lands here.
	if w.awaitFlight(); w.takeBacks != taken {
		return w.takeBackErr
	}
	return nil
}

// waitPieces calls syncClock, then waits until the stamps of pieces are durable on
// their clocks, both with the lock released. It skips the pieces that an earlier
// prepare of the write found durable.
func (w *logWriter) waitPieces(ctx context.Context, pieces []piece) error {
	var waits []piece
	var needs []*log.Commit
	for _, p := range pieces {
		if slices.Contains(w.plan.durable, p) {
			continue
		}
		k, first, last, err := w.e.stampedPrefix(
			p.clock,
			p.alignment,
			p.samples,
			p.from,
		)
		if err != nil {
			return err
		}
		if k < p.samples {
			continue
		}
		waits = append(waits, p)
		needs = append(needs, &log.Commit{
			Alignment: uint64(p.alignment),
			Samples:   p.samples,
			First:     int64(first),
			Last:      int64(last),
		})
	}
	if len(waits) == 0 {
		return nil
	}
	var err, syncErr error
	w.lock.release(func() {
		if w.syncClock != nil {
			syncErr = w.syncClock(ctx)
		}
		for i, p := range waits {
			err = w.parkForStamps(ctx, func(ctx context.Context) error {
				return w.st.WaitStampsOn(ctx, p.clock, needs[i])
			})
			if err != nil {
				return
			}
		}
	})
	if err != nil {
		return errors.Join(err, syncErr)
	}
	w.plan.durable = append(w.plan.durable, waits...)
	return nil
}

// placed returns the pieces of the plan of the write, or else places n samples.
func (w *logWriter) placed(ctx context.Context, n uint32) ([]piece, error) {
	if !w.plan.made {
		return w.stamps.place(ctx, n)
	}
	w.plan.made, w.plan.durable = false, w.plan.durable[:0]
	return w.plan.pieces, nil
}

// unplan puts back the placer of a plan that no write took.
func (w *logWriter) unplan() {
	if w.plan.made {
		*w.stamps = w.plan.before
		w.plan.made = false
	}
}

// dropPlan puts back the placer of a plan that no write took, for a write that ends
// in its prepare.
func (w *logWriter) dropPlan() {
	w.unplan()
	w.plan.durable = w.plan.durable[:0]
}

// moveClock moves w, whose source went on at first on clock, to clock. It commits the
// samples of w first, since a commit reads their stamps on the clock of w, and a stored
// w syncs them, since the state takes back only the segments that w holds. The sync
// does not wait, since the prepare of the write waited for those stamps. Each key then
// starts a new segment on clock.
func (w *logWriter) moveClock(
	ctx context.Context,
	clock ChannelKey,
	first telem.TimeStamp,
) error {
	if _, _, err := w.commit(ctx, nil); err != nil {
		return err
	}
	if w.unstored {
		w.clock = clock
		return nil
	}
	if w.samples > 0 {
		return errors.Newf(
			"%d samples on clock %d have no stamps at a move to clock %d",
			w.samples,
			w.clock,
			clock,
		)
	}
	if err := w.syncIn(ctx, false, false); err != nil {
		return err
	}
	var err error
	for _, lk := range w.keys {
		if lk.h != nil {
			err = errors.Join(err, lk.h.Close())
			lk.h, lk.w = nil, nil
		}
	}
	if err != nil {
		return err
	}
	if err = w.st.MoveClock(ctx, clock, first); err != nil {
		return err
	}
	w.clock = clock
	return nil
}

// named returns the clock that Writer.Clocks names w by: for a group with a source, the
// clock of the source at start, which a move does not change, and for a group that a
// pause move made, the clock of the group that the open declared.
func (w *logWriter) named() ChannelKey {
	if w.stamps != nil && w.stamps.source != 0 {
		return w.stamps.opened
	}
	if w.moved() {
		return w.adapt.declared
	}
	return w.clock
}

// sharedClock refuses a group with a source whose clock at start is the clock of
// another group of an open, since Writer.Clocks would then name both groups alike.
// writers holds the group writers of the open, with the clocks that it did not pick.
func sharedClock(groups []Group, writers []*logWriter) error {
	for i, g := range groups {
		if g.TimeOf == 0 {
			continue
		}
		clock := writers[i].clock
		for j, o := range writers {
			if j != i && o.clock == clock {
				return validate.PathedError(channel.Wrap(g.TimeOf, errors.Wrapf(
					validate.ErrValidation,
					"the clock <%d> of the source at start is the clock of group %d",
					clock,
					j,
				)), "groups", strconv.Itoa(i), "time_of")
			}
		}
	}
	return nil
}

// timeOfTakeover returns errTimeOfTakeover for key when old or next has a source.
func timeOfTakeover(old, next *logWriter, key ChannelKey) error {
	for _, g := range []*logWriter{old, next} {
		if g.stamps != nil && g.stamps.source != 0 {
			return channel.Wrap(key, errors.Wrapf(
				errTimeOfTakeover,
				"source <%d>",
				g.stamps.source,
			))
		}
	}
	return nil
}
