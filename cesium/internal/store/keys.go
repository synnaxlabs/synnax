// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package store

import (
	"context"
	"iter"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// keys holds the keys that a call may not use as those of stored channels, because of a
// delete or of what Open found in their directory, and the keys that no open may pick
// as a clock. Its lock is taken before that of cover, and never on the executor. Delete
// holds it while it logs its intents, so a call that checks a key waits until the log
// has them. A range delete logs the intents of its clocks without it.
type keys struct {
	// Torn holds the keys whose directory holds no segment that the state names: a
	// directory that Open finds with a file other than a segment, check, undone, or
	// channel file, or one that a removal of Run left when it failed or stopped after
	// its Drop. cover holds a key whose directory a later removal left. A Delete
	// removes its files.
	Torn set.Set[channel.Key]
	// Deleting holds the keys whose delete Run has not finished.
	Deleting set.Set[channel.Key]
	// failed holds the failed removal of each deleted key until a later delete of the
	// key asks for its removal again.
	failed map[channel.Key]error
	// again holds each key of Deleting that a Delete asked for after its Drop, before
	// its directory went. When a removal left the directory, RemovalEnded then asks Run
	// to try it again.
	again set.Set[channel.Key]
	// held holds each deleted key that the last removal pass left for other keys to go
	// first, such as a clock that the segments of deleted channels still use.
	held set.Set[channel.Key]
	// removed closes, and a new one replaces it, when a removal ends or fails and when
	// Run returns, so that WaitRemoved looks again.
	removed chan struct{}
	// runEnded is true once the engine stopped, after which no removal runs.
	runEnded bool
	// Recorded holds the clocks that SetRecordedClocks named last, or nil before its
	// first call.
	Recorded set.Set[channel.Key]
	// Skipped holds the keys of the channel directories that Open skipped. Their files
	// stay until a Delete of their key.
	Skipped set.Set[channel.Key]
	// Deletes counts the entries of delete intents. It grows after the keys of an entry
	// are in Deleting, so a read can skip its check of them while it holds.
	Deletes atomic.Uint64
	// Closed is true once Close of the DB began. It changes only under the lock, so
	// Close waits for a call that holds the lock and read false.
	Closed atomic.Bool
	sync.RWMutex
}

func newKeys() keys {
	return keys{
		Torn:     set.New[channel.Key](),
		Deleting: set.New[channel.Key](),
		Skipped:  set.New[channel.Key](),
		again:    set.New[channel.Key](),
		failed:   make(map[channel.Key]error),
		removed:  make(chan struct{}),
	}
}

// signal wakes each WaitRemoved. The caller holds the lock.
func (k *keys) signal() {
	close(k.removed)
	k.removed = make(chan struct{})
}

// MarkDeleting marks the clocks whose delete intent a range delete logged.
func (k *keys) MarkDeleting(clocks []channel.Key) {
	k.Lock()
	defer k.Unlock()
	k.Deleting.Add(clocks...)
	k.Deletes.Add(1)
}

// MarkAsked marks logged, the keys whose delete intents a delete of asked logged, and
// forgets the failed removals of asked, so that Run tries them again. The caller holds
// the lock.
func (k *keys) MarkAsked(logged, asked []channel.Key) {
	for _, key := range logged {
		k.Skipped.Remove(key)
		k.Torn.Remove(key)
		k.Deleting.Add(key)
	}
	k.Retry(asked)
	k.Deletes.Add(1)
}

// Retry forgets the failed removal of each key of asked in a delete, and reports
// whether any is. The caller holds the lock.
func (k *keys) Retry(asked []channel.Key) (found bool) {
	for _, key := range asked {
		if k.Deleting.Contains(key) {
			delete(k.failed, key)
			found = true
		}
	}
	return found
}

// Removals reports whether no delete waits for Run, and returns the keys whose removal
// failed.
func (k *keys) Removals() (idle bool, failed set.Set[channel.Key]) {
	k.RLock()
	defer k.RUnlock()
	return len(k.Deleting) == 0, set.New(slices.Collect(maps.Keys(k.failed))...)
}

// Hold keeps the keys that a removal pass left for other keys to go first.
func (k *keys) Hold(pending set.Set[channel.Key]) {
	k.Lock()
	defer k.Unlock()
	k.held = pending
	k.signal()
}

// AskAgain records each key of asked whose delete Run has not finished and whose
// directory has not gone after its Drop. The caller holds the lock of the keys.
func (e *Engine) AskAgain(asked []channel.Key) {
	for _, key := range asked {
		if e.Keys.Deleting.Contains(key) && e.Dropping(key) {
			e.Keys.again.Add(key)
		}
	}
}

// RemovalEnded ends the removal of key. err is its failure, or the end of Run when
// stopped is true. dropped is true once the Drop of key is durable. The key is then
// torn when err left its files. Before Run gets here, the executor can fail to remove
// the directory, and a Delete can ask for the key again. RemovalEnded then returns true
// and does not end the removal, and Run must call DropDir again.
func (e *Engine) RemovalEnded(
	key channel.Key,
	dropped, stopped bool,
	err error,
) (again bool) {
	k := &e.Keys
	k.Lock()
	defer k.Unlock()
	if k.again.Contains(key) {
		k.again.Remove(key)
		if _, left := e.DroppingKeys(); dropped && err == nil && left.Contains(key) {
			return true
		}
	}
	if dropped {
		k.Deleting.Remove(key)
		if err != nil && !errors.Is(err, errUnsynced) {
			k.Torn.Add(key)
		}
	}
	if err == nil {
		delete(k.failed, key)
	} else if !stopped {
		k.failed[key] = err
	}
	k.signal()
	return false
}

// End wakes each WaitRemoved once the engine stopped, as no removal follows.
func (k *keys) End() {
	k.Lock()
	defer k.Unlock()
	k.runEnded = true
	k.signal()
}

// WaitRemoved waits as WaitRemoved of the DB does.
func (k *keys) WaitRemoved(ctx context.Context, asked []channel.Key) error {
	for {
		k.RLock()
		done, err := k.removalsDone(asked)
		changed := k.removed
		k.RUnlock()
		if done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// removalsDone reports whether the removals of asked ended, and returns the failed
// removal of a key, the failed removal of another key while a key of asked waits for
// other keys, or an error when Run returned first. The caller holds the lock.
func (k *keys) removalsDone(asked []channel.Key) (bool, error) {
	var pending []channel.Key
	for _, key := range asked {
		if err, failed := k.failed[key]; failed {
			return true, err
		}
		if k.Deleting.Contains(key) {
			pending = append(pending, key)
		}
	}
	if len(pending) == 0 {
		return true, nil
	}
	if slices.ContainsFunc(pending, k.held.Contains) {
		for _, key := range slices.Sorted(maps.Keys(k.failed)) {
			return true, k.failed[key]
		}
	}
	if k.runEnded {
		return true, errors.Newf(
			"run returned before the removal of the files of channels %v",
			pending,
		)
	}
	return false, nil
}

// DeleteRunning reports whether the delete of key has not finished. The caller holds
// the lock of the keys.
func (e *Engine) DeleteRunning(key channel.Key) bool {
	return e.Keys.Deleting.Contains(key) || e.Dropping(key)
}

// Usable returns nil when a call may use key, and otherwise the error of a call that
// names it: one that wraps ErrMetaInvalid when Open skipped the directory of key, and
// ErrChannelNotFound when a delete of key has not finished. The samples of such a key
// can still be visible in the state. The caller holds the lock of the keys.
func (e *Engine) Usable(key channel.Key) error {
	if e.Keys.Skipped.Contains(key) {
		return channel.Wrap(key, errors.Wrap(
			meta.ErrInvalid,
			"Open skipped the directory of the channel",
		))
	}
	if e.DeleteRunning(key) {
		return channel.Wrap(key, channel.ErrNotFound)
	}
	return nil
}

// Gone reports whether Usable refuses key.
func (e *Engine) Gone(key channel.Key) bool {
	e.Keys.RLock()
	defer e.Keys.RUnlock()
	return e.Usable(key) != nil
}

// MayHideClock reports whether key is a hidden clock when read.IsClock also reports
// it. A hidden clock is a clock that SetRecordedClocks did not name: a key that an open
// picked for a group, which holds the stamps of other keys. Before the first call of
// SetRecordedClocks, no key is a hidden clock. The caller holds the lock, and asks
// read.IsClock, which can read a part, after the lock is free.
func (k *keys) MayHideClock(key channel.Key) bool {
	return k.Recorded != nil && !k.Recorded.Contains(key) &&
		!k.Deleting.Contains(key) && !k.Skipped.Contains(key)
}

// MayHideAmong returns each of clocks that is not one of asked and for which
// MayHideClock reports true. The caller holds the lock.
func (k *keys) MayHideAmong(
	clocks iter.Seq[channel.Key],
	asked []channel.Key,
) []channel.Key {
	named := set.New(asked...)
	var maybe []channel.Key
	for key := range clocks {
		if !named.Contains(key) && k.MayHideClock(key) {
			maybe = append(maybe, key)
		}
	}
	return maybe
}

// CheckRange returns an error that wraps validate.ErrValidation when tr starts after
// its end, ErrDBClosed after Close, and the error of ctx when ctx ended.
func (e *Engine) CheckRange(ctx context.Context, tr telem.TimeRange) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !tr.Valid() {
		return errors.Wrapf(
			validate.ErrValidation,
			"time range start %d cannot be after time range end %d",
			tr.Start,
			tr.End,
		)
	}
	if e.Keys.Closed.Load() {
		return ErrDBClosed
	}
	return nil
}

// WriteError returns the error that refuses each stored write while the recovery entry
// of Open is pending: its cause, or ErrDBClosed after Close. Otherwise it returns nil.
func (e *Engine) WriteError() error {
	err := e.restartError()
	if err != nil && e.Keys.Closed.Load() {
		return ErrDBClosed
	}
	return err
}

// WaitForRange waits until e can change what tr holds. It returns the errors of
// CheckRange, and the cause while the recovery entry of Open is pending.
func (e *Engine) WaitForRange(ctx context.Context, tr telem.TimeRange) error {
	if err := e.CheckRange(ctx, tr); err != nil {
		return err
	}
	if err := e.WriteError(); err != nil {
		return err
	}
	select {
	case <-e.Ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	return e.CheckRange(ctx, tr)
}

// WaitForRanges returns the errors of WaitForRange for each of trs, and waits once.
func (e *Engine) WaitForRanges(ctx context.Context, trs []telem.TimeRange) error {
	for _, tr := range trs {
		if err := e.CheckRange(ctx, tr); err != nil {
			return err
		}
	}
	return e.WaitForRange(ctx, telem.TimeRange{})
}

// AnyRecorded reports whether SetRecordedClocks named one of keys. The caller does not
// hold the lock.
func (k *keys) AnyRecorded(keys ...channel.Key) bool {
	k.RLock()
	defer k.RUnlock()
	return slices.ContainsFunc(keys, k.Recorded.Contains)
}

// UsedInParts reports whether a part holds a live record on clock of a key that is not
// clock and not in gone. kills are those of each key in a snapshot of the state. A
// clock can gain a user after it returns, unless the snapshot holds its delete intent.
func (e *Engine) UsedInParts(
	clock channel.Key,
	kills map[channel.Key][]state.Kill,
	gone set.Set[channel.Key],
) (bool, error) {
	count := e.Register()
	defer e.Unregister(count)
	// Load waits out a request of the state that drops parts.
	e.State.Load(nil, nil)
	return e.Ckpt.Cache().Used(
		clock,
		e.State.Parts(),
		func(key channel.Key) ([]state.Kill, bool) {
			return kills[key], !gone.Contains(key) && e.State.Channel(key) != nil
		},
	)
}

// ClockUsers returns, for each clock, the other keys with samples on it. It reads the
// records of all keys in one pass. A part that it cannot read goes to the error
// handler, and the users that only that part names can stay out.
func (e *Engine) ClockUsers() (map[channel.Key]set.Set[channel.Key], error) {
	users := make(map[channel.Key]set.Set[channel.Key])
	return users, e.ScanSegments(
		slices.Sorted(e.State.Keys()),
		func(key channel.Key, seg state.Segment) {
			if seg.Clock == key || seg.Pointers.Len() == 0 {
				return
			}
			if users[seg.Clock] == nil {
				users[seg.Clock] = set.New[channel.Key]()
			}
			users[seg.Clock].Add(key)
		},
		func(state.Part, []*state.Channel) {},
	)
}

// SnapshotClockUsers returns, for each clock in s, the other keys that store a segment
// on it. It leaves out the keys that only a part names, which Engine.ClockUsers reads.
func SnapshotClockUsers(s *state.Snapshot) map[channel.Key]set.Set[channel.Key] {
	users := make(map[channel.Key]set.Set[channel.Key])
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			if seg.Clock == ch.Key {
				continue
			}
			if users[seg.Clock] == nil {
				users[seg.Clock] = set.New[channel.Key]()
			}
			users[seg.Clock].Add(ch.Key)
		}
	}
	return users
}

// LiveKeys returns, in rising order, each stored key that no delete removes.
func (e *Engine) LiveKeys() []channel.Key {
	e.Keys.RLock()
	defer e.Keys.RUnlock()
	var keys []channel.Key
	for key := range e.State.Keys() {
		if !e.DeleteRunning(key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// RecordedAmong returns each of keys whose samples the records tell of, and apart from
// them each one whose directory Open skipped or found torn. It leaves out a key that a
// delete removes, whose records stay until Run drops them.
func (e *Engine) RecordedAmong(keys []channel.Key) (recorded, others []channel.Key) {
	e.Keys.RLock()
	defer e.Keys.RUnlock()
	for _, key := range keys {
		switch {
		case e.DeleteRunning(key):
		case e.Keys.Skipped.Contains(key) || e.Keys.Torn.Contains(key):
			others = append(others, key)
		default:
			recorded = append(recorded, key)
		}
	}
	return recorded, others
}

// HiddenAmong returns each of clocks, the clocks of samples, that has no channel and
// that keys do not hold.
func (e *Engine) HiddenAmong(clocks, keys []channel.Key) []channel.Key {
	e.Keys.RLock()
	defer e.Keys.RUnlock()
	return e.Keys.MayHideAmong(slices.Values(clocks), keys)
}
