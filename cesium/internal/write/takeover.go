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

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// MoveKeys moves keys between two open writers, as DB.Takeover does.
func MoveKeys(
	ctx context.Context,
	e *store.Engine,
	from, to *Writer,
	keys []channel.Key,
) error {
	if from == to {
		return errors.Mark(errors.Wrap(
			validate.ErrValidation,
			"a writer does not take over its own keys",
		), ErrTakeoverRefused)
	}
	for {
		var found bool
		err := retryMove(ctx, from, to, func() (old, next *logWriter, err error) {
			if err = to.check(); err != nil {
				return nil, nil, err
			}
			if err = from.check(); err != nil {
				return nil, nil, errors.Mark(err, ErrTakeoverRefused)
			}
			old, next, err = crossing(from, to, keys)
			if found = old != nil; !found {
				return nil, nil, err
			}
			return old, next, takeover(ctx, e, from, to, old, next, keys)
		})
		if err != nil || !found {
			return err
		}
	}
}

// retryMove calls move with the locks of both writers held, until it does not fail with
// a flightError or an error that wraps state.ErrStampsNotDurable. move returns the
// group of from and the group of to that it moves keys between. It chooses them at each
// call, since a pause can move a key to another group while no call holds the locks.
// Between the calls, retryMove waits for the sync or the stamps that the error names,
// with both locks free.
func retryMove(
	ctx context.Context,
	from, to *Writer,
	move func() (old, next *logWriter, err error),
) error {
	locked := func() (*logWriter, *logWriter, error) {
		defer lockBoth(from, to)()
		return move()
	}
	for {
		old, next, err := locked()
		if f, ok := errors.AsType[flightError](err); ok {
			select {
			case <-f.done:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		if !errors.Is(err, state.ErrStampsNotDurable) {
			return err
		}
		if err = from.waitStamps(ctx, old); err != nil {
			return err
		}
		if err = to.waitStamps(ctx, next); err != nil {
			return err
		}
	}
}

// flightError is the error of a move that has to wait for a sync of one of its groups,
// which needs both locks free.
type flightError struct{ done <-chan struct{} }

func (flightError) Error() string { return "a sync of the writer is in progress" }

// lockBoth takes the locks of a and b in the order of their opens, and returns the
// function that releases them.
func lockBoth(a, b *Writer) func() {
	if b.order < a.order {
		a, b = b, a
	}
	a.lock.Lock()
	b.lock.Lock()
	return func() {
		b.lock.Unlock()
		a.lock.Unlock()
	}
}

// crossing returns a group of from that claims one of keys and the group of to that
// writes and does not claim it, or nil when there is no such key. It returns an error
// that wraps errors.ErrUnsupported when one of the two groups of a key has TimeOf, and
// a validation error when they share a clock or one of them stores no samples. The
// caller holds the locks of both writers.
func crossing(
	from, to *Writer,
	keys []channel.Key,
) (old, next *logWriter, err error) {
	for _, old := range from.groups {
		for _, next := range to.groups {
			key, ok := sharedKey(old, next, keys)
			if !ok {
				continue
			}
			// Two groups with TimeOf of one source also share a clock.
			if err = timeOfTakeover(old, next, key); err != nil {
				return nil, nil, err
			}
			if old.clock == next.clock || old.unstored || next.unstored {
				return nil, nil, errors.Wrap(
					validate.ErrValidation,
					"a takeover needs two writers that store samples on two clocks",
				)
			}
			if len(old.movable(next, keys)) > 0 {
				return old, next, nil
			}
		}
	}
	return nil, nil, nil
}

// sharedKey returns the first of keys that a and b both write, and whether there is
// one.
func sharedKey(a, b *logWriter, keys []channel.Key) (channel.Key, bool) {
	for _, k := range keys {
		if k == a.clock || k == b.clock {
			continue
		}
		_, inA := a.byKey[k]
		if _, inB := b.byKey[k]; inA && inB {
			return k, true
		}
	}
	return 0, false
}

// takeover moves keys from old, a group of from, to next, a group of to on another
// clock, with the locks of both writers held. It returns an error that wraps
// state.ErrStampsNotDurable, or a flightError, and moves nothing, while the move has to
// wait for stamps or a sync. old seals the open segment of each moved key, whose
// samples are durable by then, so a key that moves back starts a new segment. A failed
// seal fails from, and the keys stay with to.
func takeover(
	ctx context.Context,
	e *store.Engine,
	from, to *Writer,
	old, next *logWriter,
	keys []channel.Key,
) error {
	moved := old.movable(next, keys)
	for _, g := range []*logWriter{old, next} {
		if g.flight != nil {
			return flightError{done: g.flight.done}
		}
	}
	if _, _, err := old.commitVisible(ctx, nil); err != nil {
		return errors.Mark(from.fail(err), ErrTakeoverRefused)
	}
	err := old.syncStored(ctx)
	if errors.Is(err, state.ErrStampsNotDurable) {
		return err
	} else if err != nil {
		return errors.Mark(from.fail(err), ErrTakeoverRefused)
	}
	moving := make([]channel.Key, len(moved))
	for i, lk := range moved {
		moving[i] = lk.ch.Key
	}
	ok, err := old.st.MoveTo(ctx, next.st, moving)
	if err != nil {
		return err
	}
	if !ok {
		return errors.Mark(errors.Wrapf(
			errors.ErrUnsupported,
			"the writer of clock %d is bounded",
			old.clock,
		), ErrTakeoverRefused)
	}
	taken := make([]*logKey, len(moved))
	for i, lk := range moved {
		taken[i] = next.byKey[lk.ch.Key]
		if lk.h == nil || from.err != nil {
			continue
		}
		if err = from.fail(old.seal(lk)); err != nil {
			e.ErrorHandler(channel.Wrap(lk.ch.Key, err))
			continue
		}
		lk.id, lk.committed, lk.dirty = 0, 0, false
	}
	old.signalDue()
	old.readUnclaimed()
	next.readUnclaimed()
	return to.fail(next.takeOver(taken, next.start))
}

// placeAfter makes the next sample of w, a writer of data against the stored stamps of
// its clock with no source, go on after the newest stored sample of moved, the keys
// that a claim of free keys gave it, when w would place that sample at or before it.
// The claims of moved start after that sample, so a place at or before it overlaps it
// at the commit.
func (w *logWriter) placeAfter(moved []*logKey) {
	p := w.stamps
	if p == nil || p.source != 0 {
		return
	}
	for _, lk := range moved {
		ch := w.e.State.Channel(lk.ch.Key)
		if ch == nil {
			continue
		}
		r, ok := ch.At(ch.SearchLE(telem.TimeStampMax))
		if last := r.Pointer; ok && r.Segment.Clock == w.clock && last.Last > p.last {
			p.next, p.last = last.Alignment.AddSamples(last.Samples), last.Last
		}
	}
}

// waitStamps waits until the stamps that the commits of g need are durable, with the
// lock of w free. It returns nil when the clock took them back, which the next sync of
// g reports.
func (w *Writer) waitStamps(ctx context.Context, g *logWriter) error {
	if !g.e.Appends.Enter() {
		return store.ErrDBClosed
	}
	defer g.e.Appends.Exit()
	w.lock.Lock()
	defer w.lock.Unlock()
	err := g.waitStamps(ctx, true)
	if waitEnded(err) || errors.Is(err, store.ErrDBClosed) {
		return err
	}
	return nil
}
