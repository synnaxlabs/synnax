// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Clocks tells which clocks a delete can cut with the samples that they time.
type Clocks interface {
	// Unheld returns the clocks of clocks whose stamps nothing needs once their samples
	// are gone.
	Unheld(ctx context.Context, clocks []cesium.ChannelKey) ([]cesium.ChannelKey, error)
}

// SetClocks injects what tells which clocks a delete of a time range can cut. It must
// be called before deleting time ranges of samples that a clock times.
func (s *Service) SetClocks(c Clocks) { s.clocks.Store(&c) }

// DeleteTimeRange deletes timeRanges in the specified channels, as
// cesium.DB.DeleteTimeRange does. It is idempotent, and skips a channel with no data in
// them, and each free or virtual channel. It keeps the newest saved sample of a channel
// that a writer records, and the writer goes on. It fails with control.ErrUnauthorized,
// naming the writer, when a persist only writer holds part of a time range, and with
// validate.ErrValidation, naming the channel, when a time range holds both samples that
// a writer records and stored samples that are newer than them.
func (s *Service) DeleteTimeRange(
	ctx context.Context,
	keys channel.Keys,
	timeRanges ...telem.TimeRange,
) error {
	return s.deleteTimeRanges(ctx, s.cfg.TS.DeleteTimeRange, keys, timeRanges)
}

// ExpireTimeRange deletes as DeleteTimeRange does, for a caller that keeps samples only
// for a time, once that time ends. OnHistoryChange reports the delete as
// HistoryExpired.
func (s *Service) ExpireTimeRange(
	ctx context.Context,
	keys channel.Keys,
	timeRanges ...telem.TimeRange,
) error {
	return s.deleteTimeRanges(ctx, s.cfg.TS.ExpireTimeRange, keys, timeRanges)
}

// deleteTimeRanges deletes timeRanges in keys with del, a delete of cesium.DB.
func (s *Service) deleteTimeRanges(
	ctx context.Context,
	del func(
		ctx context.Context,
		keys, clocks []cesium.ChannelKey,
		timeRanges ...telem.TimeRange,
	) error,
	keys channel.Keys,
	timeRanges []telem.TimeRange,
) error {
	stored, clocks, err := s.cut(ctx, keys, timeRanges)
	if err == nil {
		err = del(ctx, stored.Uint32(), clocks, timeRanges...)
	}
	return s.writer.NameHolder(err)
}

// PreviewDelete returns what a DeleteTimeRange of keys over each of timeRanges takes
// and frees, and how much of it lies in each of inside. It reads no sample, so the
// sizes are estimates. It deletes nothing and never makes a write wait.
func (s *Service) PreviewDelete(
	ctx context.Context,
	keys channel.Keys,
	timeRanges, inside []telem.TimeRange,
) (DeletePreview, error) {
	stored, clocks, err := s.cut(ctx, keys, timeRanges)
	if err != nil {
		return DeletePreview{}, err
	}
	return s.cfg.TS.PreviewDelete(ctx, stored.Uint32(), clocks, timeRanges, inside)
}

// cut returns what a delete of timeRanges in keys cuts: the stored channels of keys,
// and the clocks of their data that nothing else holds.
func (s *Service) cut(
	ctx context.Context,
	keys channel.Keys,
	timeRanges []telem.TimeRange,
) (stored channel.Keys, clocks []cesium.ChannelKey, err error) {
	if stored, err = s.stored(ctx, keys); err != nil {
		return nil, nil, err
	}
	clocks, err = s.unheldClocks(ctx, stored, timeRanges)
	return stored, clocks, err
}

// unheldClocks returns the clocks of the data of stored that a delete of timeRanges can
// cut, with those of the data between them. Every other clock keeps its stamps.
func (s *Service) unheldClocks(
	ctx context.Context,
	stored channel.Keys,
	timeRanges []telem.TimeRange,
) ([]cesium.ChannelKey, error) {
	if len(timeRanges) == 0 {
		return nil, nil
	}
	whole := timeRanges[0]
	for _, tr := range timeRanges[1:] {
		whole = whole.Union(tr)
	}
	clocks, err := s.cfg.TS.Clocks(ctx, stored.Uint32(), whole)
	if err != nil || len(clocks) == 0 {
		return nil, err
	}
	holders := s.clocks.Load()
	if holders == nil || *holders == nil {
		return nil, errors.New("cannot delete a time range: SetClocks was not called")
	}
	return (*holders).Unheld(ctx, clocks)
}

// stored returns the keys of keys that are neither free nor virtual, in order. It
// returns the cesium.ErrChannelNotFound of a key with no record.
func (s *Service) stored(ctx context.Context, keys channel.Keys) (channel.Keys, error) {
	notFree := lo.Reject(keys, func(k channel.Key, _ int) bool { return k.Free() })
	if len(notFree) == 0 {
		return nil, nil
	}
	rp := s.resolver.Load()
	if rp == nil || *rp == nil {
		return nil, errors.New(
			"cannot delete a time range: no channel resolver configured",
		)
	}
	records, err := (*rp).Resolve(ctx, notFree)
	if err != nil {
		return nil, err
	}
	for _, k := range notFree {
		if _, ok := records[k]; !ok {
			return nil, channel.Error{Key: k, Err: cesium.ErrChannelNotFound}
		}
	}
	return lo.Reject(
		notFree,
		func(k channel.Key, _ int) bool { return records[k].LeasedVirtual() },
	), nil
}
