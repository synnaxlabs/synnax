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
// that wraps errors.ErrUnsupported on the old layout, when from is bounded, or when a
// group of either writer that holds a key has TimeOf. Other sessions may use from
// during Takeover, and to may not be in use.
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
	if len(from.groups) == 0 || len(to.groups) == 0 {
		return errors.Mark(errors.Wrap(
			errors.ErrUnsupported,
			"the old layout moves no key between writers",
		), ErrHandoffRefused)
	}
	var gained []ChannelKey
	for {
		var found bool
		err := retryMove(ctx, from, to, func() (old, next *logWriter, err error) {
			if err = to.check(); err != nil {
				return nil, nil, err
			}
			if err = from.check(); err != nil {
				return nil, nil, errors.Mark(err, ErrHandoffRefused)
			}
			old, next, err = crossing(from, to, keys)
			if found = old != nil; !found {
				return nil, nil, err
			}
			moved, err := db.takeover(ctx, from, to, old, next, keys)
			if err != nil {
				return old, next, err
			}
			// Two groups of from can give the keys of one group of to.
			gained = append(gained, moved...)
			next.setFloor(gained)
			return old, next, nil
		})
		if err != nil || !found {
			return err
		}
	}
}

// crossing returns a group of from that claims one of keys and the group of to that
// writes and does not claim it, or nil when there is no such key. It returns an error
// that wraps errors.ErrUnsupported when one of the two groups of a key has TimeOf, and
// a validation error when they share a clock or one of them stores no samples. The
// caller holds the locks of both writers.
func crossing(
	from, to *Writer,
	keys []ChannelKey,
) (old, next *logWriter, err error) {
	for _, old := range from.groups {
		for _, next := range to.groups {
			key, ok := sharedKey(old, next, keys)
			if !ok {
				continue
			}
			// Two groups with TimeOf of one source also share a clock.
			if err = timeOfHandoff(old, next, key); err != nil {
				return nil, nil, err
			}
			if old.clock == next.clock || old.unstored || next.unstored {
				return nil, nil, errors.Wrap(
					validate.ErrValidation,
					"a takeover needs two writers that store samples on two clocks",
				)
			}
			if moved, _ := old.movable(next, keys); len(moved) > 0 {
				return old, next, nil
			}
		}
	}
	return nil, nil, nil
}

// sharedKey returns the first of keys that a and b both write, and whether there is
// one.
func sharedKey(a, b *logWriter, keys []ChannelKey) (ChannelKey, bool) {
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
// clock, with the locks of both writers held, and returns the moved keys. It returns an
// error that wraps state.ErrStampsNotDurable, or a flightError, and moves nothing,
// while
// the move has to wait for stamps or a sync. old seals the open segment of each moved
// key, whose samples are durable by then, so a key that moves back starts a new
// segment. A failed seal fails from, and the keys stay with to.
func (db *DB) takeover(
	ctx context.Context,
	from, to *Writer,
	old, next *logWriter,
	keys []ChannelKey,
) ([]ChannelKey, error) {
	moved, _ := old.movable(next, keys)
	for _, g := range []*logWriter{old, next} {
		if g.flight != nil {
			return nil, flightError{done: g.flight.done}
		}
	}
	if _, err := old.commitVisible(ctx, nil); err != nil {
		return nil, errors.Mark(from.fail(err), ErrHandoffRefused)
	}
	if err := syncMove(ctx, from, to, old, next, false); err != nil {
		return nil, err
	}
	old.dropUnstamped(moved)
	moving := keysOf(moved)
	ok, err := old.st.MoveTo(ctx, next.st, moving)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.Mark(errors.Wrapf(
			errors.ErrUnsupported,
			"the writer of clock %d is bounded",
			old.clock,
		), ErrHandoffRefused)
	}
	old.floor = 0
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
	return moving, to.fail(next.takeOver(taken, next.start))
}
