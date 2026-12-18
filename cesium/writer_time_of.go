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
	"strconv"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// timeOfClock returns the clock of the sample of source at start, for the group at
// index i of an open: the clock of the visible pointer that holds it, or else the clock
// of the open writer that claims source at start. It refuses a source that is missing,
// that is a clock, or that times itself, and a start that is not a sample of source.
// It returns the restart error while recovery is pending, for an unstored writer too.
func (db *DB) timeOfClock(
	source ChannelKey,
	start telem.TimeStamp,
	i int,
) (ChannelKey, error) {
	refuse := func(err error) error {
		return validate.PathedError(err, "groups", strconv.Itoa(i), "time_of")
	}
	if err := db.restartError(); err != nil {
		return 0, err
	}
	db.mu.RLock()
	ch, ok := db.channelOf(source)
	if !ok {
		err := db.noChannelError(source)
		db.mu.RUnlock()
		return 0, refuse(err)
	}
	db.mu.RUnlock()
	switch {
	case ch.IsIndex:
		return 0, refuse(channel.Wrap(source, errors.Wrap(
			validate.ErrValidation,
			"the source of a group is a clock",
		)))
	case ch.Index == source || db.engine.storesOwnStamps(source):
		return 0, refuse(channel.Wrap(source, errors.Wrap(
			validate.ErrValidation,
			"the source of a group times itself",
		)))
	}
	r, _, found, spans, err := db.engine.sourceSample(source, start)
	if err != nil {
		return 0, err
	}
	if found {
		return r.Segment.Clock, nil
	}
	if !spans {
		clock, err := db.engine.state.HolderClock(source, start, start)
		if err != nil || clock != 0 {
			return clock, err
		}
	}
	return 0, refuse(channel.Wrap(source, ErrNoSampleAtStart))
}

// sourceDeleted returns ErrSourceDeleted for source when it has no channel.
func (db *DB) sourceDeleted(source ChannelKey) error {
	db.mu.RLock()
	defer db.mu.RUnlock()
	if _, ok := db.channelOf(source); ok {
		return nil
	}
	return channel.Wrap(source, ErrSourceDeleted)
}

// moveClock moves w, whose source went on at first on clock, to clock. It commits the
// samples of w first, since a commit reads their stamps on the clock of w, and a stored
// w syncs them, since the state takes back only the segments that w holds. Each key
// then starts a new segment on clock.
func (w *logWriter) moveClock(
	ctx context.Context,
	clock ChannelKey,
	first telem.TimeStamp,
) error {
	if _, _, err := w.commit(ctx, nil); err != nil {
		return err
	}
	if w.unstored {
		w.clock = clock
		return nil
	}
	if w.samples > 0 {
		return errors.Newf(
			"%d samples on clock %d have no stamps at a move to clock %d",
			w.samples,
			w.clock,
			clock,
		)
	}
	if err := w.syncIn(ctx, true); err != nil {
		return err
	}
	var err error
	for _, lk := range w.keys {
		if lk.h != nil {
			err = errors.Join(err, lk.h.Close())
			lk.h, lk.w = nil, nil
		}
	}
	if err != nil {
		return err
	}
	if err = w.st.MoveClock(ctx, clock, first); err != nil {
		return err
	}
	w.clock = clock
	return nil
}

// named returns the clock that Writer.Clocks names w by: for a group with a source, the
// clock of the source at start, which a move does not change.
func (w *logWriter) named() ChannelKey {
	if w.stamps != nil && w.stamps.source != 0 {
		return w.stamps.opened
	}
	return w.clock
}

// sharedClock refuses a group with a source whose clock at start is the clock of
// another group of an open, since Writer.Clocks would then name both groups alike.
// writers holds the group writers of the open, with the clocks that it did not pick.
func sharedClock(groups []Group, writers []*logWriter) error {
	for i, g := range groups {
		if g.TimeOf == 0 {
			continue
		}
		clock := writers[i].clock
		for j, o := range writers {
			if j != i && o.clock == clock {
				return validate.PathedError(channel.Wrap(g.TimeOf, errors.Wrapf(
					validate.ErrValidation,
					"the clock <%d> of the source at start is the clock of group %d",
					clock,
					j,
				)), "groups", strconv.Itoa(i), "time_of")
			}
		}
	}
	return nil
}

// timeOfHandoff returns ErrTimeOfHandoff for key when old or next has a source.
func timeOfHandoff(old, next *logWriter, key ChannelKey) error {
	for _, g := range []*logWriter{old, next} {
		if g.stamps != nil && g.stamps.source != 0 {
			return channel.Wrap(key, errors.Wrapf(
				ErrTimeOfHandoff,
				"source <%d>",
				g.stamps.source,
			))
		}
	}
	return nil
}
