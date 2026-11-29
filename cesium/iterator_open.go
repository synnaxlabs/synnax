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
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

func (db *DB) OpenIterator(cfg IteratorConfig) (*Iterator, error) {
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	internal, err := db.newStreamIterator(cfg)
	if err != nil {
		// return early to prevent panic in wrapStreamIterator
		return nil, err
	}
	return wrapStreamIterator(internal), nil
}

// NewStreamIterator opens a segment that reads the DB in time order, as OpenIterator
// does. Each IteratorRequest sent to its inlet gets zero or more responses with frames,
// then one response of the IteratorResponseVariantAck variant with the command, the
// request's sequence number, and whether the command succeeded. Close the inlet to
// close the segment: it serves the requests in progress, closes its outlet, and returns
// any error through the context passed to Flow.
func (db *DB) NewStreamIterator(
	cfg IteratorConfig,
) (confluence.Segment[IteratorRequest, IteratorResponse], error) {
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.newStreamIterator(cfg)
}

func (db *DB) newStreamIterator(cfg IteratorConfig) (si *streamIterator, err error) {
	var (
		internal []*unary.Iterator
		cache    = index.NewCache()
	)
	defer func() {
		if err == nil {
			return
		}
		for _, iter := range internal {
			if iter != nil {
				err = errors.Combine(err, iter.Close())
			}
		}
	}()
	for _, key := range cfg.Channels {
		if uDB, ok := db.mu.dbs.unary[key]; ok {
			iter, iterErr := uDB.OpenIterator(unary.IteratorConfig{
				Bounds:        cfg.Bounds,
				AutoChunkSize: cfg.AutoChunkSize,
				Reduction:     cfg.Reduction,
				Cache:         cache,
			})
			if iterErr != nil {
				return nil, iterErr
			}
			internal = append(internal, iter)
			continue
		}
		if vdb, ok := db.mu.dbs.virtual[key]; ok {
			return nil, channel.Wrap(vdb.Channel().Key, errors.Wrap(
				query.ErrUnsupported,
				"cannot open an iterator on a virtual channel",
			))
		}
		return nil, channel.Wrap(key, channel.ErrNotFound)
	}
	_, limited := cfg.Reduction.Variant.(telem.LimitReduction)
	return &streamIterator{
		internal: internal,
		validateCommand: validate.NewInclusiveBoundsChecker(
			IteratorCommandNext,
			IteratorCommandSetBounds,
		),
		cache:     cache,
		limited:   limited,
		chunkSize: db.chunkSize,
	}, nil
}
