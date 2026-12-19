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
	err := db.domain.Place(ctx, db.findPlace)
	if db.cfg.Channel.IsIndex {
		db.index().Unread = err != nil && db.HasUnplaced()
	}
	db.warnUnplaced(
		"kept a domain out of reads, because its timestamps are unknown",
		db.domain.Unplaced(),
	)
	return db.wrapError(err)
}

func (db *DB) warnUnplaced(msg string, unplaced []domain.Unplaced) {
	for _, u := range unplaced {
		db.cfg.L.Warn(
			msg,
			zap.Stringer("channel", db.cfg.Channel),
			zap.String("file", u.File),
			zap.Int64("bytes", int64(u.Size)),
			zap.Stringer("domain", u.TimeRange),
		)
	}
}

// HasUnplaced reports whether a domain of db has no place, so readers do not see its
// samples.
func (db *DB) HasUnplaced() bool { return len(db.domain.Unplaced()) > 0 }

// findPlace finds the range of a domain with a lost bound.
func (db *DB) findPlace(
	ctx context.Context,
	stored telem.TimeRange,
	r domain.RangeReader,
) (telem.TimeRange, bool, error) {
	if db.cfg.Channel.IsIndex {
		return db.placeStamps(stored, r)
	}
	return db.placeSamples(ctx, stored, r)
}

// locate returns the range that holds the samples of a domain with a lost bound, or
// zero when it is unknown, and whether the next Place can give the domain a range.
func (db *DB) locate(
	ctx context.Context,
	stored telem.TimeRange,
	r domain.RangeReader,
) (telem.TimeRange, bool, error) {
	tr, ok, err := db.findPlace(ctx, stored, r)
	if err != nil {
		return telem.TimeRange{}, false, err
	}
	if ok {
		if stored.Start != 0 {
			// The one sample of the domain can be later than its start.
			tr.Start = tr.End - 1
		}
		return tr, true, nil
	}
	if !db.cfg.Channel.IsIndex {
		return telem.TimeRange{}, db.index().Unread, nil
	}
	tr, _, err = db.stampRange(stored, r)
	return tr, false, err
}

// placeStamps finds the range of a domain of an index from its own timestamps.
func (db *DB) placeStamps(
	stored telem.TimeRange,
	r domain.RangeReader,
) (telem.TimeRange, bool, error) {
	tr, count, err := db.stampRange(stored, r)
	if err != nil || count == 0 {
		return telem.TimeRange{}, false, err
	}
	if stored.Start != 0 {
		if count != 1 || tr.Start < stored.Start {
			return telem.TimeRange{}, false, nil
		}
		return stored.Start.Range(tr.End), true, nil
	}
	if tr.End > stored.End {
		return telem.TimeRange{}, false, nil
	}
	return tr.Start.Range(stored.End), true, nil
}

// stampRange returns the range from the first to the last timestamp of r, and the count
// of the timestamps. It returns zeros when r ends in a part of a timestamp, or when the
// first timestamp is after the last one.
func (db *DB) stampRange(
	stored telem.TimeRange,
	r domain.RangeReader,
) (telem.TimeRange, int64, error) {
	count, whole, err := db.resolver.count(r, stored)
	if err != nil || !whole {
		return telem.TimeRange{}, 0, err
	}
	first, err := readStamp(r, 0)
	if err != nil {
		return telem.TimeRange{}, 0, err
	}
	last, err := readStamp(r, count-1)
	if err != nil || last < first {
		return telem.TimeRange{}, 0, err
	}
	return first.Range(last + 1), count, nil
}

// readStamp returns the timestamp at position pos of r.
func readStamp(r domain.RangeReader, pos int64) (telem.TimeStamp, error) {
	buf := make([]byte, telem.TimestampT.Density())
	if _, err := r.ReadAt(buf, pos*int64(len(buf))); err != nil {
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
		if err != nil || !ok || !whole || count != 1 {
			return telem.TimeRange{}, false, err
		}
		return stored.Start.Range(stamp + 1), true, nil
	}
	if whole {
		start, ok, err := db.index().StampBefore(ctx, stored.End, count)
		if err != nil {
			return telem.TimeRange{}, false, err
		}
		if ok {
			return start.Range(stored.End), true, nil
		}
	}
	// The start can be right: a crash can leave such a domain past the end of its
	// index, and TruncateToIndex cuts it.
	zero, ok, err := db.index().LookupStamp(ctx, 0, 0, index.MustBeContinuous)
	if err != nil || !ok || zero != index.Exactly[telem.TimeStamp](0) {
		return telem.TimeRange{}, false, err
	}
	return stored, true, nil
}
