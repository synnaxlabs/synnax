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

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Types returns the data types of the segments of key that hold a stamp in tr, each
// once, oldest segment first. It reads the pointers of the segments and no samples. A
// key with no segment in tr has no types. A part that it cannot read goes to the error
// handler, and the types of the segments in that part stay out. It returns ErrDBClosed
// after Close, and the error of ctx when ctx ends first.
func (db *DB) Types(
	ctx context.Context,
	key ChannelKey,
	tr telem.TimeRange,
) ([]telem.DataType, error) {
	db.guard.check()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !tr.Valid() {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"time range start %d cannot be after time range end %d",
			tr.Start,
			tr.End,
		)
	}
	select {
	case <-db.engine.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	if tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the read of parts uses.
	count := db.engine.register()
	defer db.engine.unregister(count)
	return db.engine.typesOf(key, tr), nil
}

// typesOf returns the types of Types, from the records of key in parts, then from its
// segments in memory.
func (e *engine) typesOf(key ChannelKey, tr telem.TimeRange) []telem.DataType {
	ch := e.state.Channel(key)
	if ch == nil {
		return nil
	}
	var (
		codes []uint8
		add   = func(seg state.Segment) {
			for _, c := range codes {
				if c == seg.DataType {
					return
				}
			}
			codes = append(codes, seg.DataType)
		}
	)
	if ch.Oldest != 0 {
		p := &state.Preload{}
		if _, err := e.ckpt.Cache().
			Reaching(p, ch, tr.Start, tr.End-1, false); err != nil {
			e.errorHandler(errors.Wrapf(
				err,
				"failed to read the data types of channel %d in parts",
				key,
			))
		}
		for _, seg := range p.Segments {
			add(seg)
		}
	}
	for seg := range ch.All() {
		if reaches(seg.Pointers, tr) {
			add(*seg)
		}
	}
	types := make([]telem.DataType, len(codes))
	for i, c := range codes {
		types[i] = telem.DataTypeCode(c).DataType()
	}
	return types
}
