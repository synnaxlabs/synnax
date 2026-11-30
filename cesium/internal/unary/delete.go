// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// OpenDelete takes control of tr so that del deletes it, and returns an error if a
// writer controls part of tr. Writers that open on tr wait until the caller calls
// release, and MarkClosed refuses until then. del returns the time ranges whose history
// it changed, as domain.DB.Delete does.
func (db *DB) OpenDelete(
	tr telem.TimeRange,
) (del func(context.Context) ([]telem.TimeRange, error), release func(), err error) {
	if !tr.Valid() {
		return nil, nil, db.wrapError(errors.Newf(
			"delete start %d cannot be after delete end %d",
			tr.Start,
			tr.End,
		))
	}
	if release, err = db.openNonWriteOp(tr, "delete"); err != nil {
		return nil, nil, err
	}
	return func(ctx context.Context) ([]telem.TimeRange, error) {
		changes, err := db.domain.Delete(
			ctx,
			tr,
			db.calculateStartOffset,
			db.calculateEndOffset,
		)
		if len(changes) > 0 {
			db.resolver.invalidate()
		}
		if err != nil {
			return changes, db.wrapError(err)
		}
		return changes, nil
	}, release, nil
}

// GarbageCollect removes unused telemetry data in the unaryDB. It is NOT safe to call
// concurrently with other GarbageCollect methods.
func (db *DB) GarbageCollect(ctx context.Context) error {
	if db.closed.Load() {
		return ErrDBClosed
	}
	if err := db.domain.GarbageCollect(ctx); err != nil {
		return db.wrapError(err)
	}
	db.resolver.invalidate()
	return nil
}

// resolveByteOffset opens a short-lived domain iterator at domainStart and asks
// the resolver for the byte offset of the given sample index. Used by the
// delete path, where calculateStart/EndOffset are invoked as closures without
// access to an existing iterator.
func (db *DB) resolveByteOffset(
	ctx context.Context,
	domainStart telem.TimeStamp,
	sampleOffset int64,
) (off telem.Size, err error) {
	iter := db.domain.OpenIterator(
		domain.IterRange(domainStart.SpanRange(telem.TimeSpanMax)),
	)
	defer func() { err = errors.Combine(err, iter.Close()) }()
	if !iter.SeekGE(ctx, domainStart) {
		return 0, errors.Newf("cannot find domain starting at %s", domainStart)
	}
	return db.resolver.byteOffset(ctx, iter, sampleOffset)
}

// openNonWriteOp takes control of tr for an operation that does not write. It returns
// ErrDBClosed if db is closed.
func (db *DB) openNonWriteOp(
	tr telem.TimeRange,
	opName string,
) (release func(), err error) {
	// MarkClosed sets closed before it reads pending, so one of the two sees the other.
	db.pending.Add(1)
	if db.closed.Load() {
		db.pending.Add(-1)
		return nil, ErrDBClosed
	}
	g, _, err := db.controller.OpenGate(
		xcontrol.GateConfig[channel.Key, *controlledWriter]{
			Exclusive: new(true),
			TimeRange: tr,
			Authority: xcontrol.AuthorityAbsolute,
			Subject:   xcontrol.Subject{Key: uuid.New().String(), Name: opName},
			OpenResource: func() (*controlledWriter, error) {
				return &controlledWriter{
					Writer:     nil,
					channelKey: db.cfg.Channel.Key,
				}, nil
			},
		},
	)
	if err != nil {
		db.pending.Add(-1)
		return nil, db.wrapError(err)
	}
	return func() {
		g.Release()
		db.pending.Add(-1)
	}, nil
}

// calculateStartOffset calculates the distance from a domain's start to the given time
// stamp. Additionally, it "snaps" the time stamp to the nearest previous sample + 1.
// calculateOffset returns the calculated offset, the "snapped" time stamp, and any
// errors.
//
// **THIS METHOD SHOULD NOT BE CALLED BY UNARY!** It should only be passed as a closure
// to domain.Delete.
//
// The logic here is complicated due to the four possible cases with regard to the
// distance approximation:
//
//   - Case 1: Start of domain is exact, target ts is exact
//     This is the simplest case: the distance approximation is exact, and the
//     target timestamp does not need to be snapped to the nearest sample.
//
//   - Case 2: Start of domain is exact, target ts is inexact
//     This case is also simple: we want to delete as little as possible, so we use
//     the upper distance approximation as the distance offset and use the previous
//     sample as the end of the previous domain. For example, if the index looks
//     like: 1 3 5 7 9, the domain starts at 1, and the target is 8, we would use
//     the upper offset (4) and treat 9 as the first sample to delete, while using
//     the timestamp of the previous sample as the end of the previous domain, i.e.
//     7 * Second + 1.
//
//   - Case 3: Start of domain is inexact, target is exact
//     This case happens thanks to index cutoffs, which makes it possible that the
//     start timestamp of a domain is not an actual sample in the domain. In this
//     case, we would use the lower distance approximation instead. For example:
//     if the index is 11 13 15 17 19, but the domain starts at 9 * Second + 1,
//     the start of the domain is inexact. With a target of 17, we would use the
//     lower offset 3 as the delete offset, and use the lower timestamp approximation
//     of 15 * Second + 1.
//
//   - Case 4: Start of domain is inexact, target is inexact
//     Again use the example of 11 13 15 17 19 with the domain starting at
//     9 * Second + 1. If the target is 16, then the offset approximation is
//     (Lower: 2, Upper: 4). However, the actual offset we want is 3, therefore,
//     we must compute (Lower + Upper) / 2. As for the timestamp, we still use the
//     upper approximation for timestamp, i.e. 15 * Second + 1.
//
//     Note the edge case here: if the target timestamp is before the first sample, then
//     the offset approximation is (-1, 1), which results in an error when we stamp with
//     offset-1. Therefore, in this case, we mark the offset to 0 and do not try
//     to snap to a timestamp.
func (db *DB) calculateStartOffset(
	ctx context.Context,
	domainStart telem.TimeStamp,
	ts telem.TimeStamp,
) (telem.Size, telem.TimeStamp, error) {
	approxDist, err := db.index().Distance(
		ctx,
		telem.TimeRange{Start: domainStart, End: ts},
		index.MustBeContinuous,
	)
	if err != nil {
		return 0, 0, err
	}
	sampleOffset := approxDist.Upper
	if !approxDist.Exact() {
		if sampleOffset, ts, err = db.snapStart(
			ctx,
			domainStart,
			ts,
			approxDist,
		); err != nil {
			return 0, 0, err
		}
	}
	byteOff, err := db.resolveByteOffset(ctx, domainStart, sampleOffset)
	if err != nil {
		return 0, 0, err
	}
	return byteOff, ts, nil
}

// snapStart resolves the inexact distance approxDist from domainStart to ts for
// calculateStartOffset. It returns the sample offset of the first deleted sample and
// ts snapped to the last kept sample + 1.
func (db *DB) snapStart(
	ctx context.Context,
	domainStart telem.TimeStamp,
	ts telem.TimeStamp,
	approxDist index.DistanceApproximation,
) (int64, telem.TimeStamp, error) {
	switch {
	case !approxDist.StartExact && !approxDist.EndExact:
		// If both start and end are inexact, sampleOffset is in between the two.
		// (Note that the start is only inexact because of domain cutoff).
		sampleOffset := (approxDist.Lower + approxDist.Upper) / 2
		// We stamp to sampleOffset - 1 here since if we are approximating the start
		// sampleOffset, we want to stamp the last written sample.
		if sampleOffset == 0 {
			return sampleOffset, ts, nil
		}
		approxStamp, err := db.index().Stamp(
			ctx,
			domainStart,
			sampleOffset-1,
			index.MustBeContinuous,
		)
		if err != nil {
			return 0, 0, err
		}
		return sampleOffset, approxStamp.Upper + 1, nil
	case !approxDist.StartExact:
		// If start is inexact, we must use the lower approximation. (Note that the
		// start is only inexact because of domain cutoff).
		sampleOffset := approxDist.Lower
		approxStamp, err := db.index().Stamp(
			ctx,
			domainStart,
			sampleOffset-1,
			index.MustBeContinuous,
		)
		if err != nil {
			return 0, 0, err
		}
		return sampleOffset, approxStamp.Lower + 1, nil
	default:
		sampleOffset := approxDist.Upper
		approxStamp, err := db.index().Stamp(
			ctx,
			domainStart,
			sampleOffset-1,
			index.MustBeContinuous,
		)
		if err != nil {
			return 0, 0, err
		}
		return sampleOffset, approxStamp.Upper + 1, nil
	}
}

// calculateEndOffset calculates the distance from a domain's start to the given time
// stamp. Additionally, it "snaps" the time stamp to the nearest next sample.
// calculateOffset returns the calculated offset, the "snapped" time stamp, and any
// errors.
//
// **THIS METHOD SHOULD NOT BE CALLED BY UNARY!** It should only be passed as a closure
// to domain.Delete.
func (db *DB) calculateEndOffset(
	ctx context.Context,
	domainStart telem.TimeStamp,
	ts telem.TimeStamp,
) (telem.Size, telem.TimeStamp, error) {
	approxDist, err := db.index().Distance(
		ctx,
		telem.TimeRange{Start: domainStart, End: ts},
		index.MustBeContinuous,
	)
	if err != nil {
		return 0, 0, err
	}
	sampleOffset := approxDist.Upper
	if !approxDist.Exact() {
		if sampleOffset, ts, err = db.snapEnd(
			ctx,
			domainStart,
			approxDist,
		); err != nil {
			return 0, 0, err
		}
	}
	byteOff, err := db.resolveByteOffset(ctx, domainStart, sampleOffset)
	if err != nil {
		return 0, 0, err
	}
	return byteOff, ts, nil
}

// snapEnd resolves the inexact distance approxDist from domainStart for
// calculateEndOffset. It returns the sample offset of the first kept sample and that
// sample's time stamp.
func (db *DB) snapEnd(
	ctx context.Context,
	domainStart telem.TimeStamp,
	approxDist index.DistanceApproximation,
) (int64, telem.TimeStamp, error) {
	switch {
	case !approxDist.StartExact && !approxDist.EndExact:
		// If both start and end are inexact, sampleOffset is in between the two.
		// (Note that the start is only inexact because of domain cutoff).
		sampleOffset := (approxDist.Lower + approxDist.Upper) / 2
		approxStamp, err := db.index().Stamp(
			ctx,
			domainStart,
			sampleOffset,
			index.MustBeContinuous,
		)
		if err != nil {
			return 0, 0, err
		}
		return sampleOffset, approxStamp.Lower, nil
	case !approxDist.StartExact:
		// If start is inexact, we must use the lower approximation. (Note that the
		// start is only inexact because of domain cutoff).
		sampleOffset := approxDist.Lower
		approxStamp, err := db.index().Stamp(
			ctx,
			domainStart,
			sampleOffset,
			index.MustBeContinuous,
		)
		if err != nil {
			return 0, 0, err
		}
		return sampleOffset, approxStamp.Upper, nil
	default:
		sampleOffset := approxDist.Upper
		approxStamp, err := db.index().Stamp(
			ctx,
			domainStart,
			sampleOffset,
			index.MustBeContinuous,
		)
		if err != nil {
			return 0, 0, err
		}
		return sampleOffset, approxStamp.Lower, nil
	}
}
