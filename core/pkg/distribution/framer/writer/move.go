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
	"math"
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

// movesLate reports whether each data channel that c writes is one of commands, so
// that a late sample on its clock can take another time, or else why it cannot.
func movesLate(c *clockWriter, commands channel.Keys) (bool, LateOutcome) {
	var known, data int
	for _, key := range c.member.keys {
		if key == c.clock {
			continue
		}
		data++
		if slices.Contains(commands, channel.Key(key)) {
			known++
		}
	}
	switch {
	case known == 0 || c.unindexed != nil:
		return false, LateOutcomeNotCommand
	case known < data:
		return false, LateOutcomeDataOnClock
	default:
		return true, 0
	}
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
		if key == w.clock || w.lackedAtRead(key) || slices.Contains(w.left, key) {
			continue
		}
		times := s.commands[key]
		if times != nil &&
			last < times.besides(s.subject)-telem.TimeStamp(maxCommandAge) {
			old = append(old, key)
		} else {
			fresh = append(fresh, key)
		}
	}
	return old, fresh
}

// behind splits keys by whether a command at the time own is more than maxCommandAge
// older than the last command on the channel, of any subject.
func (s *session) behind(
	keys []cesium.ChannelKey,
	own telem.TimeStamp,
) (behind, rest []cesium.ChannelKey) {
	for _, key := range keys {
		times := s.commands[key]
		if times != nil && own < times.last()-telem.TimeStamp(maxCommandAge) {
			behind = append(behind, key)
		} else {
			rest = append(rest, key)
		}
	}
	return behind, rest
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
// committed, so leaving commits them first. With a left channel, it returns true only
// when the session lacks control of a channel of w, since write also reports the skip
// of left.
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
// of old keep its time, and those of fresh take the time that movedTime gives. It
// leaves out each channel of fresh whose last command, of any subject, is more than
// maxCommandAge newer.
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
	behind, fresh := s.behind(fresh, stampAt(in.Get(w.clock), 0))
	if len(behind) > 0 {
		s.addLate(late, behind, LateOutcomeLeftOut)
	}
	left := slices.Concat(old, behind)
	if len(old) > 0 {
		fresh := slices.Concat(fresh, behind)
		if kept, keptRefused, err = s.keepTime(ctx, w, in, fresh, write); err != nil {
			return kept, false, err
		}
	}
	if len(fresh) == 0 && len(left) > 0 {
		for key := range in.Entries() {
			keptRefused = keptRefused || w.lackedAtRead(key)
		}
		return kept, keptRefused, nil
	}
	out, refused, err := s.leaving(ctx, w, left, func() (cesium.Frame, bool, error) {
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
			return s.placeUnstored(w, in, late, LateOutcomeFutureStored)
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

// placeUnstored returns in, one sample of the clock of w that late refused, for the
// relay to stream at its own time, without the channels that lack control and those
// with an old command. The response names it with outcome, and the old commands as left
// out. placeUnstored returns true when the session lacks control of a channel of in.
// The response does not name such a channel, since a write with a time that fits skips
// it too.
func (s *session) placeUnstored(
	w *clockWriter,
	in cesium.Frame,
	late cesium.LateError,
	outcome LateOutcome,
) (cesium.Frame, bool, error) {
	if in.Get(w.clock).Len() == 0 {
		s.addLate(late, nil, LateOutcomeLeftOut)
		return cesium.Frame{}, false, nil
	}
	old, fresh := s.byAge(w, in)
	behind, fresh := s.behind(fresh, stampAt(in.Get(w.clock), 0))
	old = append(old, behind...)
	var refused bool
	for key := range in.Entries() {
		refused = refused || w.lackedAtRead(key)
	}
	if len(old) > 0 {
		s.addLate(late, old, LateOutcomeLeftOut)
	}
	if len(fresh) == 0 && (refused || len(old) > 0) {
		return cesium.Frame{}, refused, nil
	}
	s.addLate(late, fresh, outcome)
	stamp := stampAt(in.Get(w.clock), 0)
	if s.unstored == 0 || s.unstored.SampleIndex() >= math.MaxUint32-1 {
		var err error
		if s.unstored, err = s.ts.NewUnstoredAlignment(); err != nil {
			return cesium.Frame{}, false, err
		}
	} else if stamp <= s.unstoredStamp {
		s.unstored = s.unstored.AddSamples(1)
	}
	s.unstoredStamp = stamp
	var out cesium.Frame
	for key, series := range in.Entries() {
		if key == w.clock || slices.Contains(fresh, key) {
			series.Alignment = s.unstored
			out = out.Append(key, series)
		}
	}
	s.unstored = s.unstored.AddSamples(1)
	s.pieces = append(s.pieces, piece{c: w, fr: out})
	return out, refused, nil
}

// addLate adds one sample of keys that err refused to the late samples that the
// response names with outcome.
func (s *session) addLate(
	err cesium.LateError,
	keys []cesium.ChannelKey,
	outcome LateOutcome,
) {
	clock := channel.Key(err.Clock)
	i := slices.IndexFunc(s.late, func(l Late) bool {
		return l.Clock == clock && l.Outcome == outcome
	})
	if i < 0 {
		i = len(s.late)
		s.late = append(s.late, Late{Clock: clock, Outcome: outcome})
	}
	late := &s.late[i]
	for _, key := range keys {
		if k := channel.Key(key); !slices.Contains(late.Keys, k) {
			late.Keys = append(late.Keys, k)
		}
	}
	late.Samples++
	late.Stamp, late.Last = err.Stamp, err.Last
}
