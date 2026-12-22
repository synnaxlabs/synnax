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

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Handoff moves keys of clock from the writer from to the writer to, as one event. Open
// to with Inheriting, so that the claims of from do not refuse its open. Handoff first
// commits the samples of from on clock, with no skip. The other clocks of both writers
// do not change.
//
// When from claims clock and keys hold it, or there are no keys and to writes clock,
// every key that from claims on clock moves, also one that to does not write, with the
// records that from has not logged. Both writers then start a new stretch, and a later
// Sync or Close of to makes the moved records durable, which one of from no longer
// does. A writer of data without its clock takes clock this way: Handoff then also
// commits its samples, as the first write of the clock does.
//
// Otherwise only the keys move that from claims and that to writes: those of keys, or
// all of them with no keys. from keeps the rest, and its stretch. Handoff first syncs
// from on clock, and waits for the stamps of its commits as Sync does. The samples of a
// moved key that clock has not stamped are dropped, and the Close of from returns an
// error that wraps ErrSamplesDropped with their count. With no such key, Handoff moves
// nothing and returns nil.
//
// to claims each moved key from its start, from the end of the last commit of the key
// when that is later, or from its first write when it opened with no start. A to that
// writes data without its clock places its next sample after the last stored sample of
// a moved key when it would place it at or before that sample. A write of a moved key
// on from fails as a write of a key that another writer claims. Handoff waits for a
// time range delete of a moved key, and fails as an open of to does when its start lies
// in other stored data of the key.
//
// An error that is marked with ErrHandoffRefused is one of from, which then gives no
// key, or of a from that is to. The caller closes from, and the next write of to claims
// the keys. Handoff fails with a validation error when one of the writers does not
// write on clock or stores no samples, and with an error that wraps
// errors.ErrUnsupported when a group of either
// writer on clock has TimeOf. It moves nothing on an error, and closes neither writer.
// Other sessions may use from during Handoff, and to may not be in use.
func (db *DB) Handoff(
	ctx context.Context,
	clock ChannelKey,
	from, to *Writer,
	keys ...ChannelKey,
) error {
	db.guard.check()
	if db.closed.Load() {
		return ErrDBClosed
	}
	if from == to {
		return errors.Mark(errors.Wrap(
			validate.ErrValidation,
			"a writer does not hand off to itself",
		), ErrHandoffRefused)
	}
	return retryMove(ctx, from, to, func() (old, next *logWriter, err error) {
		if len(from.groups) == 0 || len(to.groups) == 0 {
			return nil, nil, errors.Mark(errors.Wrap(
				errors.ErrUnsupported,
				"the old layout hands off no writer",
			), ErrHandoffRefused)
		}
		old, next = from.group(clock), to.group(clock)
		if old == nil || next == nil || old.unstored || next.unstored {
			return nil, nil, errors.Wrapf(
				validate.ErrValidation,
				"a handoff of clock %d needs two writers that store samples on it",
				clock,
			)
		}
		return old, next, handoff(ctx, from, to, old, next, keys)
	})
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

// flightError is the error of a handoff that has to wait for a sync of one of its
// groups, which needs both locks free.
type flightError struct{ done <-chan struct{} }

func (flightError) Error() string { return "a sync of the writer is in progress" }

// handoff moves keys from old, a group of from, to next, a group of to, with the locks
// of both writers held. It returns an error that wraps state.ErrStampsNotDurable, or a
// flightError, and moves nothing, while the move has to wait for stamps or a sync.
func handoff(
	ctx context.Context,
	from, to *Writer,
	old, next *logWriter,
	keys []ChannelKey,
) error {
	if err := to.check(); err != nil {
		return err
	}
	refuse := func(err error) error {
		return errors.Mark(err, ErrHandoffRefused)
	}
	if err := from.check(); err != nil {
		return refuse(err)
	}
	moved, whole := old.movable(next, keys)
	// A pause move keeps a key of from on the clock, so no writer can be the gainer of
	// the clock while from holds the segments that the move left.
	if invariants.Enabled && whole && slices.ContainsFunc(
		old.extra,
		func(lk *logKey) bool { return lk.unclaimed != nil && lk.w != nil },
	) {
		panic("cesium: a handoff of a whole clock whose writer holds left segments")
	}
	if len(moved) == 0 {
		return nil
	}
	for _, g := range []*logWriter{old, next} {
		if g.flight != nil {
			return flightError{done: g.flight.done}
		}
	}
	if err := timeOfHandoff(old, next, moved[0].ch.Key); err != nil {
		return err
	}
	if _, err := old.commitVisible(ctx, nil); err != nil {
		return refuse(from.fail(err))
	}
	if err := syncMove(ctx, from, to, old, next, whole); err != nil {
		return err
	}
	if !whole {
		old.dropUnstamped(moved)
	}
	ok, err := old.handTo(ctx, next, moved, whole)
	if err != nil {
		return err
	}
	if ok {
		next.placeAfter(moved)
		if whole {
			old.floor = 0
			next.setFloor(keysOf(moved))
		}
		return nil
	}
	return refuse(errors.Wrapf(
		errors.ErrUnsupported,
		"the writer of clock %d is bounded",
		old.clock,
	))
}

// lockBoth takes the locks of a and b in the order of their opens, and returns the
// function that releases them.
func lockBoth(a, b *Writer) func() {
	if b.lock.order < a.lock.order {
		a, b = b, a
	}
	a.lock.Lock()
	b.lock.Lock()
	return func() {
		b.lock.Unlock()
		a.lock.Unlock()
	}
}

// syncMove makes durable the records that a move from old to next needs before it, as
// handoff does. A part move syncs old first. A whole move to a writer of data that
// takes the clock commits next and syncs both, since next logs its commits after their
// stamps. It returns an error that wraps state.ErrStampsNotDurable while a sync has to
// wait for stamps, and marks a failure of from with ErrHandoffRefused.
func syncMove(
	ctx context.Context,
	from, to *Writer,
	old, next *logWriter,
	whole bool,
) error {
	takes := whole && next.stamps != nil
	if takes {
		if _, err := next.commitVisible(ctx, nil); err != nil {
			return to.fail(err)
		}
		takes = len(next.logged) > 0
	}
	if !whole || takes {
		err := old.syncStored(ctx)
		if errors.Is(err, state.ErrStampsNotDurable) {
			return err
		} else if err != nil {
			return errors.Mark(from.fail(err), ErrHandoffRefused)
		}
	}
	if !takes {
		return nil
	}
	err := next.syncStored(ctx)
	if errors.Is(err, state.ErrStampsNotDurable) {
		return err
	}
	return to.fail(err)
}

// placeAfter makes the next sample of w, a writer of data against the stored stamps of
// its clock, go on after the newest stored sample of moved, the keys that a handoff or
// a claim of free keys gave it, when w would place that sample at or before it. The
// claims of moved start after that sample, so a place at or before it overlaps it at
// the commit.
func (w *logWriter) placeAfter(moved []*logKey) {
	p := w.stamps
	if p == nil || p.stopped {
		return
	}
	var (
		last  state.Pointer
		found bool
	)
	for _, lk := range moved {
		ch := w.e.state.Channel(lk.ch.Key)
		if ch == nil {
			continue
		}
		r, ok := ch.At(ch.SearchLE(telem.TimeStampMax))
		if ok && r.Segment.Clock == w.clock && (!found || r.Pointer.Last > last.Last) {
			last, found = r.Pointer, true
		}
	}
	if !found || !p.placesBy(last) {
		return
	}
	// rejoin finds the pointer of the clock that holds the stamp of the last sample at
	// the next place call, as for samples that went ahead of the visible stamps.
	p.started, p.ahead = true, true
	p.next, p.from = last.Alignment.AddSamples(last.Samples), last.First
}

// placesBy reports whether p places its next sample at or before the last sample of
// last, a stored pointer of a key on the clock of p. The stretches of a clock do not
// overlap in time, so a next sample in another stretch than last comes before it when
// the first stamp of the pointer of the clock that holds it does.
func (p *placer) placesBy(last state.Pointer) bool {
	switch {
	case !p.started:
		return p.start <= last.Last
	case p.next.DomainIndex() == last.Alignment.DomainIndex():
		return p.next < last.Alignment.AddSamples(last.Samples)
	default:
		return p.from <= last.Last
	}
}

// waitStamps waits until the stamps that the commits of g need are durable, with the
// lock of w free. It returns nil when the clock took them back, which the next sync of
// g reports.
func (w *Writer) waitStamps(ctx context.Context, g *logWriter) error {
	if !g.e.appends.enter() {
		return ErrDBClosed
	}
	defer g.e.appends.exit()
	w.lock.Lock()
	defer w.lock.Unlock()
	err := g.waitStamps(ctx, true)
	if waitEnded(err) || errors.Is(err, ErrDBClosed) {
		return err
	}
	return nil
}
