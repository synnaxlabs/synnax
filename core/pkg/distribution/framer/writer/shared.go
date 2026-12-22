// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"slices"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// writeShared writes st, the series of the clock of c, through the shared writer of the
// session, and returns st without the series that it skipped. It reads control of the
// clock and waits as readWrite does, then writes under the read lock of the clock's
// entry only. A write of a key that another member holds moves the key to the session,
// or waits for the handoff to be possible, and runs again. It also runs again when the
// holder closed or failed to open meanwhile.
func (s *session) writeShared(
	ctx context.Context,
	c *clockWriter,
	st cesium.Frame,
) (cesium.Frame, bool, error) {
	if c.deferred != nil && holdsSamples(st, c.clock) {
		if err := s.lockedJoin(c); err != nil {
			return st, false, err
		}
	}
	if _, err := c.readWrite(ctx, s.gates.skipWrite, s.gates.drain); err != nil {
		return st, false, err
	}
	// Each move moves at least one key, so the moves end. A wait moves none, nor does a
	// holder that closed.
	for moves := 0; moves <= len(s.route); {
		left := s.controls.left.Load()
		c.entry.mu.RLock()
		written, skipped, err := s.w.Write(ctx, st, s.skipLacked)
		if err == nil {
			s.wrote(st, written)
		}
		c.entry.mu.RUnlock()
		if err == nil {
			return written, skipped, nil
		}
		held, ok := errors.AsType[cesium.HeldError](err)
		if !ok {
			return written, skipped, s.explain(st, err)
		}
		moved, hErr := s.handOff(ctx, st, held, left, err)
		if hErr != nil {
			return written, skipped, hErr
		}
		if moved {
			moves++
		}
	}
	return st, false, errors.New("the writes of a frame moved no held key")
}

// lackedAtRead reports whether the session lacked control of key when the running call
// read control of the key's clock, or whether the running call leaves key out.
func (s *session) lackedAtRead(key cesium.ChannelKey) bool {
	c, ok := s.route[key]
	return ok && (c.lackedAtRead(key) || slices.Contains(c.left, key))
}

// wrote records written, the frame that a write of st through the shared writer
// returned. The caller holds the entries' locks to read.
func (s *session) wrote(st, written cesium.Frame) {
	for _, c := range s.ws {
		// A write of data without its clock also returns the stamps of the data.
		stamps := holdsSamples(st, c.clock) && holdsSamples(written, c.clock)
		if holds(written, c.member.keys) {
			c.member.writes.Add(1)
			s.markStored(c.member, stamps)
		}
		if stamps {
			c.entry.stamped(c.member)
			if c.deferred != nil {
				c.deferred, c.took = nil, true
			}
		}
	}
}

// explain explains a refusal err of a write of st, as clockWriter.explain does.
func (s *session) explain(st cesium.Frame, err error) error {
	for _, c := range s.ws {
		if c.took && holds(st, c.member.keys) {
			return c.explain(st, err)
		}
	}
	return err
}

// handOff moves to the session the keys of the clock that held, the refusal err of a
// write of st, names, as far as st holds them and the session leads them. It returns
// the error that the write returns, or nil when the write runs again, with true when
// the handoff moved keys or left them out of the write, and false when it waited or a
// shared writer closed. A holder that closed after the refusal gave up its keys, so the
// write also runs again when controls.left is not left, its value before the write.
func (s *session) handOff(
	ctx context.Context,
	st cesium.Frame,
	held cesium.HeldError,
	left uint64,
	err error,
) (bool, error) {
	chErr, ok := errors.AsType[cesium.ChannelError](err)
	if !ok {
		return false, err
	}
	c, ok := s.route[chErr.Key]
	if !ok {
		return false, err
	}
	// One hold of the lock covers the reads of the leads and the move, so no transfer
	// lands between the reads of two keys to move the index without its data.
	entries := []*clockEntry{c.entry}
	if c.entry.unindexed {
		// Another session can hold a key of c in a group with another first channel.
		entries = s.controls.unindexedEntries(c.member.keys)
	}
	unlock := lockAll(entries)
	keys := make([]cesium.ChannelKey, 0, len(c.member.keys))
	var led bool
	for _, k := range c.member.keys {
		if !holds(st, []cesium.ChannelKey{k}) || c.lackedAtRead(k) {
			continue
		}
		// Of the sessions with control of a key, only the one that leads it takes the
		// key. The write skips the others, and so is refused.
		if !s.gates.leads(k) {
			c.lacked, led = append(c.lacked, k), true
			continue
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 && led {
		unlock()
		return true, nil
	}
	var (
		wait    <-chan struct{}
		members bool
		hErr    error
	)
	if c.entry.unindexed {
		wait, members, hErr = takeOver(ctx, s.ts, entries, c.member, held, keys)
	} else {
		wait, members, hErr = c.entry.handOff(ctx, s.ts, c.member, held, keys)
	}
	closed := s.controls.left.Load() != left
	unlock()
	switch {
	case hErr != nil:
		return false, hErr
	case !members && closed:
		return false, nil
	case !members:
		return false, err
	case wait == nil:
		return true, nil
	}
	return false, s.waitHandOff(ctx, c, wait)
}

// waitHandOff waits for done, which a handoff of the clock of c returned, with no lock
// held. When the wait drops a channel of c, it reads control of c again and returns.
func (s *session) waitHandOff(
	ctx context.Context,
	c *clockWriter,
	done <-chan struct{},
) error {
	dropped, err := s.gates.wait(ctx, done, c.member.keys)
	if err == nil && dropped {
		_, err = c.readWrite(ctx, s.gates.skipWrite, s.gates.drain)
	}
	return err
}

// commitShared commits the channels that the session controls through its shared
// writer, as commit does.
func (s *session) commitShared(ctx context.Context) (telem.TimeStamp, bool, error) {
	for _, c := range s.ws {
		c.readControl(s.lacks)
	}
	var (
		end     telem.TimeStamp
		refused bool
		err     error
	)
	s.readLockEntries()
	for _, c := range s.ws {
		err = errors.Join(err, c.member.takeLost())
	}
	if err == nil {
		if end, refused, err = s.w.Commit(ctx, s.skipLacked); err != nil {
			err = s.fail(err)
		}
		s.kept.Store(refused)
	}
	s.readUnlockEntries()
	if err != nil {
		return 0, false, err
	}
	if err = s.maybeSync(ctx); err != nil {
		return 0, false, err
	}
	if refused {
		return 0, true, nil
	}
	return end, false, nil
}

// syncShared syncs the shared writer of the session. It then syncs the writer of the
// holder of each clock whose handoff took records of the session that no sync covered
// since. It returns the loss of samples of the session that a failed sync of another
// writer recorded. A sync covers only the writes that it counted before it started, so
// a write beside a background sync keeps its clock dirty.
func (s *session) syncShared(ctx context.Context) error {
	moves, writes := make([]uint64, len(s.ws)), make([]uint64, len(s.ws))
	for i, c := range s.ws {
		moves[i], writes[i] = c.entry.moves.Load(), c.member.writes.Load()
	}
	err := s.w.Sync(ctx)
	if ended := err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()); !ended {
		kept := s.kept.Load()
		for i, c := range s.ws {
			if err == nil && !kept {
				c.member.coverWrites(writes[i])
			}
			c.entry.syncedBy(c.member, moves[i], err)
		}
	}
	if err != nil {
		return err
	}
	for _, c := range s.ws {
		if err = c.entry.syncMoved(ctx, c.member); err != nil {
			return err
		}
	}
	for _, c := range s.ws {
		if err = c.member.takeLost(); err != nil {
			return err
		}
	}
	return nil
}

// endShared ends the domains of the clocks of indexes through the shared writer of the
// session, as clockWriter.EndDomain does for each. It commits the channels that the
// session controls on each clock that it refuses. The decisions and the calls run under
// one hold of the entries' read locks, so no transfer lands between them.
func (s *session) endShared(ctx context.Context, indexes channel.Keys) (bool, error) {
	s.readLockEntries()
	defer s.readUnlockEntries()
	var (
		authorized    = true
		ends, refuses []cesium.ChannelKey
	)
	for _, c := range s.ws {
		if !slices.Contains(indexes, channel.Key(c.clock)) {
			continue
		}
		writes, refused := c.decideEnd(s.gates.endsDomain)
		lacks := slices.ContainsFunc(c.member.keys, s.lacks)
		switch {
		case !writes:
			authorized = authorized && !lacks && c.entry.ctl.c.LeadingState() == nil
		case c.deferred != nil && c.entry.ledByOther(c.member):
			// The writer writes the clock only once it takes it, so a skip of the clock
			// cannot keep the domain before then.
			authorized = false
		case refused || lacks:
			refuses, authorized = append(refuses, c.clock), false
		default:
			ends = append(ends, c.clock)
		}
	}
	if len(refuses) > 0 {
		if _, _, err := s.w.Commit(ctx, s.skipOutside(refuses)); err != nil {
			return false, s.fail(err)
		}
	}
	if len(ends) == 0 {
		return authorized, nil
	}
	kept, err := s.w.EndDomain(ctx, s.lacks, ends...)
	if err != nil {
		return false, s.fail(err)
	}
	return authorized && !kept, nil
}

// skipOutside returns a skip of each key that the session lacks control of, or whose
// clock is not one of clocks.
func (s *session) skipOutside(clocks []cesium.ChannelKey) func(cesium.ChannelKey) bool {
	return func(key cesium.ChannelKey) bool {
		c, ok := s.route[key]
		return !ok || s.lacks(key) || !slices.Contains(clocks, c.clock)
	}
}

// readLockEntries locks the entry of each clock of the session to read, in rising order
// of clock. Every handle of a session with a shared writer has an entry.
func (s *session) readLockEntries() {
	for _, c := range s.ws {
		c.entry.mu.RLock()
	}
}

// readUnlockEntries unlocks what readLockEntries locked.
func (s *session) readUnlockEntries() {
	for _, c := range s.ws {
		c.entry.mu.RUnlock()
	}
}
