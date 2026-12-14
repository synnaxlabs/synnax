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

	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
	"go.uber.org/zap"
)

// Place gives each domain whose start or end a delete of v0.62.0 lost its time range
// from the timestamps of the index, and then readers see it. It logs each domain that
// has no such range. Such a domain keeps its samples and stays out of reads. Place
// returns an error when it fails to read a domain, or to save the ranges it found. It
// must run before any writer or iterator opens on the DB, after SetIndex, and once the
// index itself is placed.
func (db *DB) Place(ctx context.Context) error {
	find := db.placeSamples
	if db.cfg.Channel.IsIndex {
		find = placeStamps
	}
	err := db.domain.Place(ctx, find)
	for _, u := range db.domain.Unplaced() {
		db.cfg.L.Warn(
			"kept a domain out of reads, because its timestamps are unknown",
			zap.Stringer("channel", db.cfg.Channel),
			zap.String("file", u.File),
			zap.Int64("bytes", int64(u.Size)),
			zap.Stringer("domain", u.TimeRange),
		)
	}
	return db.wrapError(err)
}

// HasUnplaced reports whether a domain of db has no place, so readers do not see its
// samples.
func (db *DB) HasUnplaced() bool { return len(db.domain.Unplaced()) > 0 }

// placeStamps finds the range of a domain of an index from its own timestamps.
func placeStamps(
	_ context.Context,
	stored telem.TimeRange,
	r domain.RangeReader,
) (telem.TimeRange, bool, error) {
	count := telem.TimestampT.Density().SampleCount(r.Size())
	if count == 0 || telem.TimestampT.Density().Size(count) != r.Size() {
		return telem.TimeRange{}, false, nil
	}
	first, err := readStamp(r, 0)
	if err != nil {
		return telem.TimeRange{}, false, err
	}
	if stored.Start != 0 {
		return stored.Start.Range(first + 1), count == 1 && stored.Start <= first, nil
	}
	last, err := readStamp(r, int64(r.Size())-int64(telem.TimestampT.Density()))
	if err != nil {
		return telem.TimeRange{}, false, err
	}
	return first.Range(stored.End), first <= last && last < stored.End, nil
}

func readStamp(r domain.RangeReader, off int64) (telem.TimeStamp, error) {
	buf := make([]byte, telem.TimestampT.Density())
	if _, err := r.ReadAt(buf, off); err != nil {
		return 0, err
	}
	return unsafe.CastBytes[telem.TimeStamp](buf)
}

// placeSamples finds the range of a domain of samples from the timestamps of the index.
func (db *DB) placeSamples(
	ctx context.Context,
	stored telem.TimeRange,
	r domain.RangeReader,
) (telem.TimeRange, bool, error) {
	count, whole, err := db.resolver.count(r, stored)
	if err != nil {
		return telem.TimeRange{}, false, err
	}
	if stored.Start != 0 {
		stamp, ok, err := db.index().FirstStamp(ctx, stored.Start)
		return stored.Start.Range(stamp + 1), ok && whole && count == 1, err
	}
	if whole {
		start, ok, err := db.index().StampBefore(ctx, stored.End, count)
		if err != nil || ok {
			return start.Range(stored.End), ok, err
		}
	}
	// The start can be right: a crash can leave such a domain past the end of its
	// index, and TruncateToIndex cuts it.
	zero, ok, err := db.index().LookupStamp(ctx, 0, 0, index.MustBeContinuous)
	return stored, ok && zero == index.Exactly[telem.TimeStamp](0), err
}
