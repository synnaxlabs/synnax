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

// writeShared writes st, the series of the group of c, through the shared writer of the
// session, and returns st without the series that it skipped. It reads control of the
// group and waits as readWrite does, then writes under the read lock of the group's
// entry only. A write of a key that another member holds moves the key to the session,
// or waits for the move to be possible, and runs again. It also runs again when the
// holder closed or failed to open meanwhile.
func (s *session) writeShared(
	ctx context.Context,
	c *clockWriter,
	st cesium.Frame,
) (cesium.Frame, bool, error) {
	if _, err := c.readWrite(ctx, s.gates.skipWrite, s.gates.drain); err != nil {
		return st, false, err
	}
	if err := s.endLostTurn(ctx, c, st); err != nil {
		return st, false, err
	}
	// Each move moves at least one key, so the moves end. A wait moves none, nor does a
	// holder that closed.
	for moves := 0; moves <= len(s.route); {
		left := s.controls.left.Load()
		c.entry.mu.RLock()
		written, skipped, err := s.w.Write(ctx, st, s.skipLacked)
		if err == nil {
			s.markStored(c.member, written)
		}
		c.entry.mu.RUnlock()
		if err == nil {
			return written, skipped, nil
		}
		held, ok := errors.AsType[cesium.HeldError](err)
		if !ok {
			return written, skipped, err
		}
		moved, hErr := s.takeHeld(ctx, st, held, left, err)
		if hErr != nil {
			return written, skipped, hErr
		}
		if moved {
			moves++
		}
	}
	return st, false, errors.New("the writes of a frame moved no held key")
}

// endLostTurn ends the domain of the clock of c when another session took a turn on a
// channel of c that times the channels of a time_of writer. The samples that the
// time_of writer wrote for that turn wait on the next stamps of the domain. With no
// end, they would land on the stamps of st, which come later, also when the session
// lacks that channel and st holds only the others. The end commits the samples of the
// group, as a move of its keys does.
func (s *session) endLostTurn(
	ctx context.Context,
	c *clockWriter,
	st cesium.Frame,
) error {
	if s.timeOf != 0 || !c.lostTurn(st) {
		return nil
	}
	c.entry.mu.RLock()
	defer c.entry.mu.RUnlock()
	_, err := s.w.EndDomain(ctx, nil, c.clock)
	return err
}

// lackedAtRead reports whether the session lacked control of key when the running call
// read control of the key's group.
func (s *session) lackedAtRead(key cesium.ChannelKey) bool {
	c, ok := s.route[key]
	return ok && c.lackedAtRead(key)
}

// takeHeld moves to the session the keys of the group that held, the refusal err of a
// write of st, names, as far as st holds them and the session leads them. It returns
// the error that the write returns, or nil when the write runs again, with true when
// takeHeld moved keys or left them out of the write, and false when it waited or a
// shared writer closed. A holder that closed after the refusal gave up its keys, so the
// write also runs again when controls.left is not left, its value before the write.
func (s *session) takeHeld(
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
	// Another session can hold a key of c in a group with another first channel. One
	// hold of the locks covers the reads of the leads and the move, so no transfer
	// lands between the reads of two keys.
	entries := s.controls.entriesOf(c.member.keys)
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
	wait, members, hErr := takeOver(ctx, s.ts, entries, c.member, held, keys)
	if hErr == nil && members && wait == nil {
		for i, k := range c.member.keys {
			if slices.Contains(keys, k) {
				c.takeTurn(i)
			}
		}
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
	return false, s.waitHolder(ctx, c, wait)
}

// waitHolder waits for done, which takeOver returned for a write of c, with no lock
// held. When the wait drops a channel of c, it reads control of c again and returns.
func (s *session) waitHolder(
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

// syncShared syncs the shared writer of the session, and returns the loss of samples of
// the session that another session recorded.
func (s *session) syncShared(ctx context.Context) error {
	if err := s.w.Sync(ctx); err != nil {
		return err
	}
	for _, c := range s.ws {
		if err := c.member.takeLost(); err != nil {
			return err
		}
	}
	return nil
}

// endShared ends the domains of clocks through the shared writer of the session, as
// clockWriter.EndDomain does for each. It commits the channels that the session
// controls on each clock that it refuses. The reads of control and the calls share one
// hold of the entries' read locks, so no transfer lands between them.
func (s *session) endShared(ctx context.Context, clocks channel.Keys) (bool, error) {
	s.readLockEntries()
	defer s.readUnlockEntries()
	var ends, refuses []cesium.ChannelKey
	for _, c := range s.ws {
		switch {
		case !slices.Contains(clocks, channel.Key(c.clock)):
		case slices.ContainsFunc(c.member.keys, s.lacks):
			refuses = append(refuses, c.clock)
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
		return len(refuses) == 0, nil
	}
	kept, err := s.w.EndDomain(ctx, s.lacks, ends...)
	if err != nil {
		return false, s.fail(err)
	}
	return len(refuses) == 0 && !kept, nil
}

// skipOutside returns a skip of each key that the session lacks control of, or whose
// clock is not one of clocks.
func (s *session) skipOutside(clocks []cesium.ChannelKey) func(cesium.ChannelKey) bool {
	return func(key cesium.ChannelKey) bool {
		c, ok := s.route[key]
		return !ok || s.lacks(key) || !slices.Contains(clocks, c.clock)
	}
}

// readLockEntries locks the entry of each group of the session to read, in rising order
// of their first channels.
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
