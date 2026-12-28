// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"context"
	"slices"
	"strconv"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// timeOfClock returns the clock of the stored sample of source at start, for the group
// at index i of an open. It refuses a source that is missing or that times itself, and
// a start that is not a stored sample of source. It returns the restart error while
// recovery is pending, for an unstored writer too.
func timeOfClock(
	e *store.Engine,
	source channel.Key,
	start telem.TimeStamp,
	i int,
) (channel.Key, error) {
	refuse := func(err error) error {
		return validate.PathedError(err, "groups", strconv.Itoa(i), "time_of")
	}
	if err := e.WriteError(); err != nil {
		return 0, err
	}
	e.Keys.RLock()
	err := e.Usable(source)
	e.Keys.RUnlock()
	if err != nil {
		return 0, refuse(err)
	}
	clock, found, err := clockOfSample(e, source, start)
	if err != nil {
		return 0, err
	}
	if found && clock != source {
		return clock, nil
	}
	// A recorded channel that another clock times now can still hold older samples on
	// its own stamps.
	_, timesItself, err := read.StoresOwnStamps(e, source)
	if err != nil {
		return 0, err
	}
	if timesItself {
		return 0, refuse(channel.Wrap(source, errors.Wrap(
			validate.ErrValidation,
			"the source of a group times itself",
		)))
	}
	if !found {
		return 0, refuse(channel.Wrap(source, ErrNoSampleAtStart))
	}
	return clock, nil
}

// planMoves readies the moves of the checked frame of w, a writer with a source, onto
// other clocks before any writer of the frame writes. It commits w, waits for the
// stamps of its commits and of the pieces on each clock that the frame leaves, and then
// for a sync of w in progress. The write then moves only onto clocks whose stamps are
// durable. A wait releases the lock, so the caller then prepares the write again.
func (w *groupWriter) planMoves(ctx context.Context) error {
	if w.stamps == nil || w.unstored || w.in.n == 0 || w.in.held || w.in.taking {
		return nil
	}
	// left is the count of the pieces before the last move, or -1 with no move.
	pieces, left, clock := w.plan.pieces, -1, w.clock
	for i, p := range pieces {
		if p.clock != clock {
			left, clock = i, p.clock
		}
	}
	if left < 0 {
		return nil
	}
	if _, _, err := w.commit(ctx, nil); err != nil {
		return err
	}
	// A take back while a wait releases the lock takes the commits of w, so the move
	// fails with it.
	taken := w.takeBacks
	if err := w.waitStamps(ctx, true); err != nil {
		return err
	}
	if err := w.waitPieces(ctx, pieces[:left]); err != nil {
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
func (w *groupWriter) waitPieces(ctx context.Context, pieces []piece) error {
	var waits []piece
	var needs []*log.Commit
	for _, p := range pieces {
		if slices.ContainsFunc(w.plan.durable, func(o piece) bool {
			return o.clock == p.clock && o.alignment == p.alignment &&
				o.samples == p.samples
		}) {
			continue
		}
		waits = append(waits, p)
		needs = append(needs, &log.Commit{
			Alignment: uint64(p.alignment),
			Samples:   p.samples,
			First:     int64(p.first()),
			Last:      int64(p.last()),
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
				return w.st.WaitStamps(ctx, p.clock, needs[i])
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

// moveClock moves w, whose source went on at first on clock, to clock. It commits the
// samples of w first, since a commit reads their stamps on the clock of w, and a stored
// w syncs them, since the state takes back only the segments that w holds. The sync
// does not wait, since the prepare of the write waited for those stamps. Each key then
// starts a new segment on clock.
func (w *groupWriter) moveClock(
	ctx context.Context,
	clock channel.Key,
	first telem.TimeStamp,
) error {
	if _, _, err := w.commit(ctx, nil); err != nil {
		return err
	}
	if w.unstored {
		w.clock = clock
		return nil
	}
	if err := w.sealReclaimable(false); err != nil {
		return err
	}
	if err := w.syncIn(ctx, false, false); err != nil {
		return err
	}
	var err error
	for _, lk := range w.keys {
		if lk.h != nil {
			err = errors.Join(err, lk.h.Close())
			lk.h, lk.w, lk.ends = nil, nil, false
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
func (w *groupWriter) named() channel.Key {
	if w.stamps != nil && w.stamps.source != 0 {
		return w.stamps.times.ch.Key
	}
	if w.moved() {
		return w.adapt.declared
	}
	return w.clock
}

// sharedClock refuses a group with a source whose clock at start is the clock of
// another group of an open, since Writer.Clocks would then name both groups alike.
// writers holds the group writers of the open, with the clocks that it did not pick.
func sharedClock(groups []Group, writers []*groupWriter) error {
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
func timeOfTakeover(old, next *groupWriter, key channel.Key) error {
	for _, g := range []*groupWriter{old, next} {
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
