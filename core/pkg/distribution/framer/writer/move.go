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

const (
	// maxCommandLag is how much older than the newest stored sample a command can be
	// and still go right after it. An older one goes no more than maxCommandLag behind
	// the clock of the Core.
	maxCommandLag = telem.Second
	// maxCommandLead is how far ahead of the clock of the Core a command that is more
	// than maxCommandLag older than the newest stored sample can go.
	maxCommandLead = 5 * telem.Second
)

// onlyCommands reports whether c writes data channels, and each of them is one of
// commands.
func onlyCommands(c *clockWriter, commands channel.Keys) bool {
	var some bool
	for _, key := range c.member.keys {
		if key == c.clock {
			continue
		}
		if !slices.Contains(commands, channel.Key(key)) {
			return false
		}
		some = true
	}
	return some && c.unindexed == nil
}

// movedTime returns the time at which a command with the time own is stored once the
// newest stored sample of its clock has the time newest, which is not before own. It
// returns false when that time is too far ahead of now, the clock of the Core.
func movedTime(own, newest, now telem.TimeStamp) (telem.TimeStamp, bool) {
	after := newest + 1
	if newest-own <= telem.TimeStamp(maxCommandLag) {
		return after, true
	}
	at := max(after, now-telem.TimeStamp(maxCommandLag))
	return at, at-now <= telem.TimeStamp(maxCommandLead)
}

// byAge splits the data channels of in that the session controlled at the last call of
// w by whether the last command of each one is old, as removeOld judges it.
func (s *session) byAge(
	w *clockWriter,
	in cesium.Frame,
) (old, fresh []cesium.ChannelKey) {
	stamps := in.Get(w.clock)
	last := stampAt(stamps, stamps.Len()-1)
	for key := range in.Entries() {
		switch {
		case key == w.clock || w.lackedAtRead(key) || slices.Contains(w.left, key):
		case last < s.commands[key].besides(s.subject)-telem.TimeStamp(maxCommandAge):
			old = append(old, key)
		default:
			fresh = append(fresh, key)
		}
	}
	return old, fresh
}

// keepTime writes in as writeFitting does, without the channels of left, and leaves out
// each sample that has no room at its own time.
func (s *session) keepTime(
	ctx context.Context,
	w *clockWriter,
	in cesium.Frame,
	left []cesium.ChannelKey,
	write clockWrite,
) (cesium.Frame, bool, error) {
	w.moves = false
	s.w.SetNewestOnly(w.clock, false)
	defer func() {
		w.moves = true
		s.w.SetNewestOnly(w.clock, true)
	}()
	return s.leaving(ctx, w, left, func() (cesium.Frame, bool, error) {
		return s.writeFitting(ctx, w, in, write)
	})
}

// leaving calls write, which writes no series of left. The calls of write that skip a
// channel can end the stretch of the clock, which needs each sample before it
// committed, so leaving commits them first.
func (s *session) leaving(
	ctx context.Context,
	w *clockWriter,
	left []cesium.ChannelKey,
	write func() (cesium.Frame, bool, error),
) (cesium.Frame, bool, error) {
	if len(left) == 0 {
		return write()
	}
	if _, err := s.commitWrite(ctx); err != nil {
		return cesium.Frame{}, false, err
	}
	w.left = left
	defer func() { w.left = nil }()
	out, _, err := write()
	return out, len(w.lacked) > 0, err
}

// placeCommand stores in, one sample of the clock of w that late refused. The channels
// of old keep its time, and those of fresh take the time that movedTime gives.
func (s *session) placeCommand(
	ctx context.Context,
	w *clockWriter,
	in cesium.Frame,
	old, fresh []cesium.ChannelKey,
	late cesium.LateError,
	write clockWrite,
) (cesium.Frame, bool, error) {
	var (
		kept        cesium.Frame
		keptRefused bool
		err         error
	)
	if len(old) > 0 {
		if kept, keptRefused, err = s.keepTime(ctx, w, in, fresh, write); err != nil {
			return kept, false, err
		}
	}
	out, refused, err := s.leaving(ctx, w, old, func() (cesium.Frame, bool, error) {
		return s.move(ctx, w, in, late, write)
	})
	return kept.Extend(out), keptRefused || refused, err
}

// move stores in, one command that late refused, at the time that movedTime gives.
// Another session can store a newer sample between two calls of write, so move tries
// again with the newest one until ctx ends.
func (s *session) move(
	ctx context.Context,
	w *clockWriter,
	in cesium.Frame,
	late cesium.LateError,
	write clockWrite,
) (cesium.Frame, bool, error) {
	own := stampAt(in.Get(w.clock), 0)
	for {
		if err := ctx.Err(); err != nil {
			return cesium.Frame{}, false, err
		}
		at, ok := movedTime(own, late.Last, telem.NewTimeStamp(s.clock.Now()))
		if !ok {
			late.Stamp = own
			return cesium.Frame{}, s.leaveOut(w, in, late), nil
		}
		var moved cesium.Frame
		for key, series := range in.Entries() {
			if key == w.clock {
				series = telem.NewSeriesV(at)
			}
			moved = moved.Append(key, series)
		}
		out, refused, err := write(ctx, w, moved)
		if err == nil {
			s.pieces = append(s.pieces, piece{c: w, fr: out, own: own})
			return out, refused, nil
		}
		if late, ok = errors.AsType[cesium.LateError](err); !ok {
			return out, false, err
		}
	}
}
