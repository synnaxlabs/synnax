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
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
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
	// torn holds the keys whose directory holds no segment that the state names: a
	// directory that Open finds with a file other than a segment, check, undone, or
	// channel file, or one that a removal of Run left when it failed or stopped after
	// its Drop. cover holds a key whose directory a later removal left. A Delete
	// removes its files.
	torn set.Set[ChannelKey]
	// deleting holds the keys whose delete Run has not finished.
	deleting set.Set[ChannelKey]
	// failed holds the failed removal of each deleted key until a later delete of the
	// key asks for its removal again.
	failed map[ChannelKey]error
	// again holds each key of deleting that a Delete asked for after its Drop, before
	// its directory went. When a removal left the directory, removalEnded then asks Run
	// to try it again.
	again set.Set[ChannelKey]
	// held holds each deleted key that the last removal pass left for other keys to go
	// first, such as a clock that the segments of deleted channels still use.
	held set.Set[ChannelKey]
	// removed closes, and a new one replaces it, when a removal ends or fails and when
	// Run returns, so that waitRemoved looks again.
	removed chan struct{}
	// runEnded is true once the engine stopped, after which no removal runs.
	runEnded bool
	// recorded holds the clocks that SetRecordedClocks named last, or nil before its
	// first call.
	recorded set.Set[ChannelKey]
	// skipped holds the keys of the channel directories that Open skipped. Their files
	// stay until a Delete of their key.
	skipped set.Set[ChannelKey]
	// deletes counts the entries of delete intents. It grows after the keys of an entry
	// are in deleting, so a read can skip its check of them while it holds.
	deletes atomic.Uint64
	// closed is true once Close of the DB began. It changes only under the lock, so
	// Close waits for a call that holds the lock and read false.
	closed atomic.Bool
	sync.RWMutex
}

func newKeys() keys {
	return keys{
		torn:     set.New[ChannelKey](),
		deleting: set.New[ChannelKey](),
		skipped:  set.New[ChannelKey](),
		again:    set.New[ChannelKey](),
		failed:   make(map[ChannelKey]error),
		removed:  make(chan struct{}),
	}
}

// signal wakes each waitRemoved. The caller holds the lock.
func (k *keys) signal() {
	close(k.removed)
	k.removed = make(chan struct{})
}

// markDeleting marks the clocks whose delete intent a range delete logged.
func (k *keys) markDeleting(clocks []ChannelKey) {
	k.Lock()
	defer k.Unlock()
	k.deleting.Add(clocks...)
	k.deletes.Add(1)
}

// markAsked marks logged, the keys whose delete intents a delete of asked logged, and
// forgets the failed removals of asked, so that Run tries them again. The caller holds
// the lock.
func (k *keys) markAsked(logged, asked []ChannelKey) {
	for _, key := range logged {
		k.skipped.Remove(key)
		k.torn.Remove(key)
		k.deleting.Add(key)
	}
	k.retry(asked)
	k.deletes.Add(1)
}

// retry forgets the failed removal of each key of asked in a delete, and reports
// whether any is. The caller holds the lock.
func (k *keys) retry(asked []ChannelKey) (found bool) {
	for _, key := range asked {
		if k.deleting.Contains(key) {
			delete(k.failed, key)
			found = true
		}
	}
	return found
}

// removals reports whether no delete waits for Run, and returns the keys whose removal
// failed.
func (k *keys) removals() (idle bool, failed set.Set[ChannelKey]) {
	k.RLock()
	defer k.RUnlock()
	return len(k.deleting) == 0, set.New(slices.Collect(maps.Keys(k.failed))...)
}

// hold keeps the keys that a removal pass left for other keys to go first.
func (k *keys) hold(pending set.Set[ChannelKey]) {
	k.Lock()
	defer k.Unlock()
	k.held = pending
	k.signal()
}

// askAgain records each key of asked whose delete Run has not finished and whose
// directory has not gone after its Drop. The caller holds the lock of the keys.
func (e *engine) askAgain(asked []ChannelKey) {
	for _, key := range asked {
		if e.keys.deleting.Contains(key) && e.dropping(key) {
			e.keys.again.Add(key)
		}
	}
}

// removalEnded ends the removal of key. err is its failure, or the end of Run when
// stopped is true. dropped is true once the Drop of key is durable. The key is then
// torn when err left its files. Before Run gets here, the executor can fail to remove
// the directory, and a Delete can ask for the key again. removalEnded then returns true
// and does not end the removal, and Run must call dropDir again.
func (e *engine) removalEnded(
	key ChannelKey,
	dropped, stopped bool,
	err error,
) (again bool) {
	k := &e.keys
	k.Lock()
	defer k.Unlock()
	if k.again.Contains(key) {
		k.again.Remove(key)
		if _, left := e.droppingKeys(); dropped && err == nil && left.Contains(key) {
			return true
		}
	}
	if dropped {
		k.deleting.Remove(key)
		if err != nil && !errors.Is(err, errUnsynced) {
			k.torn.Add(key)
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

// end wakes each waitRemoved once the engine stopped, as no removal follows.
func (k *keys) end() {
	k.Lock()
	defer k.Unlock()
	k.runEnded = true
	k.signal()
}

// waitRemoved waits as WaitRemoved of the DB does.
func (k *keys) waitRemoved(ctx context.Context, asked []ChannelKey) error {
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
func (k *keys) removalsDone(asked []ChannelKey) (bool, error) {
	var pending []ChannelKey
	for _, key := range asked {
		if err, failed := k.failed[key]; failed {
			return true, err
		}
		if k.deleting.Contains(key) {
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

// deleteRunning reports whether the delete of key has not finished. The caller holds
// the lock of the keys.
func (e *engine) deleteRunning(key ChannelKey) bool {
	return e.keys.deleting.Contains(key) || e.dropping(key)
}

// usable returns nil when a call may use key, and otherwise the error of a call that
// names it: one that wraps ErrMetaInvalid when Open skipped the directory of key, and
// ErrChannelNotFound when a delete of key has not finished. The samples of such a key
// can still be visible in the state. The caller holds the lock of the keys.
func (e *engine) usable(key ChannelKey) error {
	if e.keys.skipped.Contains(key) {
		return channel.Wrap(key, errors.Wrap(
			ErrMetaInvalid,
			"Open skipped the directory of the channel",
		))
	}
	if e.deleteRunning(key) {
		return channel.Wrap(key, channel.ErrNotFound)
	}
	return nil
}

// gone reports whether usable refuses key.
func (e *engine) gone(key ChannelKey) bool {
	e.keys.RLock()
	defer e.keys.RUnlock()
	return e.usable(key) != nil
}

// mayHideClock reports whether key is a hidden clock when isClock also reports it. A
// hidden clock is a clock that SetRecordedClocks did not name: a key that an open
// picked for a group, which holds the stamps of other keys. Before the first call of
// SetRecordedClocks, no key is a hidden clock. The caller holds the lock, and asks
// isClock, which can read a part, after the lock is free.
func (k *keys) mayHideClock(key ChannelKey) bool {
	return k.recorded != nil && !k.recorded.Contains(key) &&
		!k.deleting.Contains(key) && !k.skipped.Contains(key)
}

// checkRange returns an error that wraps validate.ErrValidation when tr starts after
// its end, ErrDBClosed after Close, and the error of ctx when ctx ended.
func (e *engine) checkRange(ctx context.Context, tr telem.TimeRange) error {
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
	if e.keys.closed.Load() {
		return ErrDBClosed
	}
	return nil
}

// writeError returns the error that refuses each stored write while the recovery entry
// of Open is pending: its cause, or ErrDBClosed after Close. Otherwise it returns nil.
func (e *engine) writeError() error {
	err := e.restartError()
	if err != nil && e.keys.closed.Load() {
		return ErrDBClosed
	}
	return err
}

// anyRecorded reports whether SetRecordedClocks named one of keys. The caller does not
// hold the lock.
func (k *keys) anyRecorded(keys ...ChannelKey) bool {
	k.RLock()
	defer k.RUnlock()
	return slices.ContainsFunc(keys, k.recorded.Contains)
}

// usedInParts reports whether a part holds a live record on clock of a key that is not
// clock and not in gone. kills are those of each key in a snapshot of the state. A
// clock can gain a user after it returns, unless the snapshot holds its delete intent.
func (e *engine) usedInParts(
	clock ChannelKey,
	kills map[ChannelKey][]state.Kill,
	gone set.Set[ChannelKey],
) (bool, error) {
	count := e.register()
	defer e.unregister(count)
	// Load waits out a request of the state that drops parts.
	e.state.Load(nil, nil)
	return e.ckpt.Cache().Used(
		clock,
		e.state.Parts(),
		func(key ChannelKey) ([]state.Kill, bool) {
			return kills[key], !gone.Contains(key) && e.state.Channel(key) != nil
		},
	)
}

// clockUsers returns, for each clock, the other keys with samples on it. It reads the
// records of all keys in one pass. A part that it cannot read goes to the error
// handler, and the users that only that part names can stay out.
func (e *engine) clockUsers() (map[ChannelKey]set.Set[ChannelKey], error) {
	users := make(map[ChannelKey]set.Set[ChannelKey])
	return users, e.scanSegments(
		slices.Sorted(e.state.Keys()),
		func(key ChannelKey, seg state.Segment) {
			if seg.Clock == key || seg.Pointers.Len() == 0 {
				return
			}
			if users[seg.Clock] == nil {
				users[seg.Clock] = set.New[ChannelKey]()
			}
			users[seg.Clock].Add(key)
		},
		func(state.Part, []*state.Channel) {},
	)
}

// clockUsers returns, for each clock in s, the other keys that store a segment on it.
func clockUsers(s *state.Snapshot) map[ChannelKey]set.Set[ChannelKey] {
	users := make(map[ChannelKey]set.Set[ChannelKey])
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			if seg.Clock == ch.Key {
				continue
			}
			if users[seg.Clock] == nil {
				users[seg.Clock] = set.New[ChannelKey]()
			}
			users[seg.Clock].Add(ch.Key)
		}
	}
	return users
}
