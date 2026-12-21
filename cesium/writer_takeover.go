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

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Takeover moves keys from the writer from to the writer to, which writes them on
// another clock. Open to with Inheriting, so that the claims of from do not refuse its
// open. Takeover first commits the samples of from on the clock of each key, with no
// skip, and syncs them. It leaves out a key that from does not claim, or that to claims
// or does not write.
//
// to claims each moved key from its start, from the end of the last commit of the key
// when that is later, or from its first write when it opened with no start. The commit
// of a first write of such a to fails when it overlaps stored samples of a moved key.
// to starts a new segment of the key, in its own data type. A write of a moved key on
// from fails as a write of a key that another writer claims, until a Takeover moves the
// key back. Takeover waits for a time range delete of a moved key, and fails as an open
// of to does when its start lies in other stored data of the key.
//
// Each clock of from moves its keys as one event. After an error, the keys of an
// earlier clock have moved, and those of the failed clock have not. An error that is
// marked with ErrHandoffRefused is one of from: the caller closes from, and the next
// write of to claims the keys. Takeover fails with a validation error when one of the
// writers stores no samples or when both write a key on one clock, and with an error
// that wraps errors.ErrUnsupported when a group of either writer that holds a key has
// TimeOf. Other sessions may use from during Takeover, and to may not be in use.
func (db *DB) Takeover(
	ctx context.Context,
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
			"a writer does not take over its own keys",
		), ErrHandoffRefused)
	}
	for _, old := range from.groups {
		for _, next := range to.groups {
			if old.clock == next.clock || !sharesKey(old, next, keys) {
				continue
			}
			if old.unstored || next.unstored {
				return errors.Wrap(
					validate.ErrValidation,
					"a takeover needs two writers that store samples",
				)
			}
			if err := retryMove(ctx, from, to, old, next, func() error {
				return db.takeover(ctx, from, to, old, next, keys)
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// sharesKey reports whether a and b both write one of keys.
func sharesKey(a, b *logWriter, keys []ChannelKey) bool {
	for _, k := range keys {
		if k == a.clock || k == b.clock {
			continue
		}
		_, inA := a.byKey[k]
		if _, inB := b.byKey[k]; inA && inB {
			return true
		}
	}
	return false
}

// takeover moves keys from old, a group of from, to next, a group of to on another
// clock, with the locks of both writers held. It returns an error that wraps
// state.ErrStampsNotDurable, or a flightError, and moves nothing, while the move has to
// wait for stamps or a sync. old seals the open segment of each moved key, whose
// samples are durable by then, so a key that moves back starts a new segment. A failed
// seal fails from, and the keys stay with to.
func (db *DB) takeover(
	ctx context.Context,
	from, to *Writer,
	old, next *logWriter,
	keys []ChannelKey,
) error {
	defer lockBoth(from, to)()
	if err := to.check(); err != nil {
		return err
	}
	if err := from.check(); err != nil {
		return errors.Mark(err, ErrHandoffRefused)
	}
	moved, _ := old.movable(next, keys)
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
		return errors.Mark(from.fail(err), ErrHandoffRefused)
	}
	if err := syncMove(ctx, from, to, old, next, false); err != nil {
		return err
	}
	old.dropUnstamped(moved)
	moving := make([]ChannelKey, len(moved))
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
		), ErrHandoffRefused)
	}
	taken := make([]*logKey, len(moved))
	for i, lk := range moved {
		taken[i] = next.byKey[lk.ch.Key]
		if lk.h == nil || from.err != nil {
			continue
		}
		if err = from.fail(old.seal(lk)); err != nil {
			db.errorHandler(channel.Wrap(lk.ch.Key, err))
			continue
		}
		lk.id, lk.committed, lk.dirty = 0, 0, false
	}
	old.signalDue()
	old.readUnclaimed()
	next.readUnclaimed()
	return to.fail(next.takeOver(taken, next.start))
}
