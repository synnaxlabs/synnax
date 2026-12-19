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

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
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
// moved key that clock has not stamped are dropped, and go to the error handler of the
// DB in one error that wraps index.ErrDiscontinuous. With no such key, Handoff moves
// nothing and returns nil.
//
// to claims each moved key from its start, from the end of the last commit of the key
// when that is later, or from its first write when it opened with no start. A write of
// a moved key on from fails as a write of a key that another writer claims. Handoff
// waits for a time range delete of a moved key, and fails as an open of to does when
// its start lies in other stored data of the key.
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
	if len(from.groups) == 0 || len(to.groups) == 0 {
		return errors.Mark(errors.Wrap(
			errors.ErrUnsupported,
			"the old layout hands off no writer",
		), ErrHandoffRefused)
	}
	if db.closed.Load() {
		return ErrDBClosed
	}
	if from == to {
		return errors.Mark(errors.Wrap(
			validate.ErrValidation,
			"a writer does not hand off to itself",
		), ErrHandoffRefused)
	}
	old, next := from.group(clock), to.group(clock)
	if old == nil || next == nil || old.unstored || next.unstored {
		return errors.Wrapf(
			validate.ErrValidation,
			"a handoff of clock %d needs two writers that store samples on it",
			clock,
		)
	}
	for {
		err := handoff(ctx, from, to, old, next, keys)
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

// handoff moves keys from old, a group of from, to next, a group of to, with the locks
// of both writers held. It returns an error that wraps state.ErrStampsNotDurable, and
// moves nothing, while the move has to wait for stamps, which needs both locks free.
func handoff(
	ctx context.Context,
	from, to *Writer,
	old, next *logWriter,
	keys []ChannelKey,
) error {
	first, second := from, to
	if second.order < first.order {
		first, second = second, first
	}
	first.lock.Lock()
	defer first.lock.Unlock()
	second.lock.Lock()
	defer second.lock.Unlock()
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
	if len(moved) == 0 {
		return nil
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
	if err != nil || ok {
		return err
	}
	return refuse(errors.Wrapf(
		errors.ErrUnsupported,
		"the writer of clock %d is bounded",
		old.clock,
	))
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
