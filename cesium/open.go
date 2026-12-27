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
	"github.com/synnaxlabs/x/observe"
)

// Open opens a Cesium database on the specified directory. If the directory is not
// empty, Open attempts to parse its subdirectories into Cesium channels. Open skips a
// channel directory whose metadata is missing or invalid, reports it to the error
// handler, and continues. It does not report a directory that holds only files that
// RestoreMeta renamed. Open finishes each delete that a crash or a Close cut short.
// Open converts a root of the old layout, and the conversion changes no file of the old
// layout. A later delete removes an old data file once no segment names it. After an
// unclean stop, Open drops the samples that a short segment file lost, from each
// channel on their index, and reports them. When the log refuses the entry of that
// recovery, as on a full disk, Open reports the cause and serves reads, and Run writes
// the entry again. ctx covers only the open.
func Open(ctx context.Context, dirname string, opts ...Option) (_ *DB, err error) {
	o, err := newOptions(dirname, opts...)
	if err != nil {
		return nil, err
	}
	if err := openFS(o); err != nil {
		return nil, err
	}
	o.L.Debug("opening cesium time series engine", o.Report().ZapFields()...)
	return openLog(ctx, o)
}

// openLog opens the database of o on its pointer log layout.
func openLog(ctx context.Context, o *options) (*DB, error) {
	changes := observe.New[HistoryChange]()
	e, recovered, err := openEngine(
		&o.engineConfig,
		func(db uint64, pointers int) (*state.Snapshot, []UnreadFile, error) {
			return convertRoot(&o.engineConfig, o.conversionProgress, db, pointers)
		},
	)
	if err != nil {
		return nil, err
	}
	readLimit := newLimiter(o.clock, o.gcCfg.Rate)
	fileLimit := newLimiter(o.clock, o.gcCfg.Rate)
	guard := &skipGuard{}
	db := &DB{
		options:        o,
		historyChanges: changes,
		guard:          guard,
		engine:         e,
		reads:          newReads(e),
		writers: &writers{
			e:         e,
			clockKeys: o.clockKeys,
			history:   changes.Notify,
			guard:     guard,
		},
		compact: newCompactor(e, readLimit, fileLimit, &o.rootConfig),
		check: newChecker(
			e,
			o.L,
			readLimit,
			fileLimit,
			o.gcCfg.TryInterval,
			changes.Notify,
		),
	}
	if err = loadChannels(e, o.metaCodec, recovered); err != nil {
		return nil, errors.Join(err, db.Close(ctx))
	}
	if len(db.engine.keys.deleting) > 0 {
		e.askDelete()
	}
	return db, nil
}

func openFS(opts *options) error {
	subFS, err := opts.fs.Sub(opts.dirname)
	opts.fs = subFS
	return err
}
