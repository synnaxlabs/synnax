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

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
)

// writeGroup writes st, the series of the group of c, and returns st without the series
// that it skipped. It reads control of the group and waits as readWrite does, then
// writes under the read lock of the group's entry only. In a session that takes keys, a
// write of a key that another member holds moves the key to the session, or waits for
// the move to be possible, and runs again. It also runs again when the holder closed or
// failed to open meanwhile.
func (s *session) writeGroup(
	ctx context.Context,
	c *clockWriter,
	st cesium.Frame,
) (cesium.Frame, bool, error) {
	if err := c.readWrite(ctx, s.gates); err != nil {
		return st, false, err
	}
	// Each move moves at least one key, so the moves end. A wait moves none, nor does a
	// holder that closed.
	for moves := 0; moves <= len(s.route); {
		left := s.svc.controls.left.Load()
		c.entry.mu.RLock()
		written, skipped, err := s.writer().Write(ctx, st, s.skipLacked)
		if err == nil {
			s.markStored(c.member, written)
		}
		c.entry.mu.RUnlock()
		if err == nil {
			return written, skipped, nil
		}
		held, ok := errors.AsType[cesium.HeldError](err)
		if !ok || !s.cfg.Mode.takes() {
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
// session closed. A holder that closed after the refusal gave up its keys, so the write
// also runs again when controls.left is not left, its value before the write.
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
	entries := s.svc.controls.entriesOf(c.member.keys)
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
	wait, members, hErr := takeOver(ctx, s.svc.cfg.TS, entries, c.member, held, keys)
	closed := s.svc.controls.left.Load() != left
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
		err = c.readWrite(ctx, s.gates)
	}
	return err
}
