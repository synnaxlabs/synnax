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
	"github.com/synnaxlabs/x/types"
)

// leasedChannels are the leased virtual channels of a writer.
type leasedChannels struct {
	keys     channel.Keys
	channels []cesium.Channel
	aligner  *aligner
	// release releases the hold of the writer on the channels.
	release func()
}

// newStorage opens the session that writes the stored channels of cfg, whose Cesium
// records are channels, and the channels of leased. gated holds both, in the order of
// the writer, which is the order the session opens their gates in. The session
// releases the hold of leased when it closes, but not when newStorage fails.
func (s *Service) newStorage(
	ctx context.Context,
	cfg Config,
	gated Config,
	channels []cesium.Channel,
	leased leasedChannels,
) (StreamWriter, error) {
	indexes := make(map[cesium.ChannelKey]cesium.ChannelKey, len(channels))
	for _, ch := range channels {
		if !ch.IsIndex && ch.Index != 0 {
			indexes[ch.Key] = ch.Index
		}
	}
	var (
		autoIndex *indexStamper
		err       error
	)
	if *cfg.AutoIndex {
		cfg = withIndexes(cfg, indexes)
		gated = withIndexes(gated, indexes)
		autoIndex = newIndexStamper(cfg.Keys.Uint32(), indexes, cfg.Start)
	}
	releaseStored, err := s.claims.hold(ctx, cfg.Keys, true)
	if err != nil {
		return nil, err
	}
	// The hold waits out a delete claim, so the channels are read again once held: a
	// channel that a delete removed fails as not found. The session also gates the
	// indexes that withIndexes adds.
	channels, err = s.cfg.TS.RetrieveChannels(ctx, cfg.Keys.Uint32()...)
	if err != nil {
		releaseStored()
		return nil, err
	}
	// The gates open after the Cesium writer, which can block, so that no other
	// session's transfer or write waits on it.
	w, err := s.cfg.TS.OpenWriter(ctx, cfg.toStorage())
	if err != nil {
		releaseStored()
		return nil, s.controls.nameHolder(err)
	}
	g, transfers, err := s.controls.openGates(
		gated,
		slices.Concat(channels, leased.channels),
	)
	if err != nil {
		err = errors.Combine(err, w.Close())
		releaseStored()
		return nil, err
	}
	s.controls.notify(transfers)
	return s.newSession(w, cfg, autoIndex, g, leased, releaseStored), nil
}

// unindexedStamper times each sample of a channel with no index 1ns after the one
// before it in the frame, from the host's clock. It is not safe for concurrent use.
type unindexedStamper[K types.SizedNumeric] struct {
	slots map[K]*stampSlot
	frame uint64
}

// stampSlot holds where a channel's last series ended, and in which frame.
type stampSlot struct {
	frame uint64
	end   telem.TimeStamp
}

func newUnindexedStamper[K types.SizedNumeric](keys []K) *unindexedStamper[K] {
	slots := make(map[K]*stampSlot, len(keys))
	for _, k := range keys {
		slots[k] = &stampSlot{}
	}
	return &unindexedStamper[K]{slots: slots}
}

func (st *unindexedStamper[K]) stamp(fr telem.Frame[K]) {
	if len(st.slots) == 0 {
		return
	}
	st.frame++
	now := telem.Now()
	for rawI, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		slot, ok := st.slots[k]
		if !ok {
			continue
		}
		start := now
		if slot.frame == st.frame {
			start = slot.end
		}
		s := fr.RawSeriesAt(rawI)
		s.TimeRange = start.SpanRange(telem.TimeSpan(s.Len()) * telem.Nanosecond)
		slot.frame, slot.end = st.frame, s.TimeRange.End
		fr.SetRawSeriesAt(rawI, s)
	}
}
