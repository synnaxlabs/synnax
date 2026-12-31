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

	"github.com/synnaxlabs/cesium/internal/check"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/cesium/internal/upgrade"
	"github.com/synnaxlabs/cesium/internal/write"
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
	e, recovered, err := store.OpenEngine(
		&o.EngineConfig,
		func(db uint64, pointers int) (*state.Snapshot, []UnreadFile, error) {
			return upgrade.ConvertRoot(
				&o.EngineConfig,
				o.conversionProgress,
				db,
				pointers,
			)
		},
	)
	if err != nil {
		return nil, err
	}
	readLimit := rewrite.NewLimiter(o.Clock, o.gcCfg.Rate)
	fileLimit := rewrite.NewLimiter(o.Clock, o.gcCfg.Rate)
	guard := &write.SkipGuard{}
	db := &DB{
		opts:           o,
		historyChanges: changes,
		guard:          guard,
		engine:         e,
		reads:          read.NewReads(e),
		writers: &write.Writers{
			E:         e,
			ClockKeys: o.clockKeys,
			History:   changes.Notify,
			Guard:     guard,
		},
		compact: rewrite.NewCompactor(
			e,
			o.gcCfg,
			readLimit,
			fileLimit,
			o.room,
			o.Version0Rewritable,
		),
		check: check.NewChecker(
			e,
			o.L,
			readLimit,
			fileLimit,
			o.gcCfg.TryInterval,
			changes.Notify,
		),
	}
	if err = store.LoadChannels(e, o.MetaCodec, recovered); err != nil {
		return nil, errors.Join(err, db.Close(ctx))
	}
	if len(db.engine.Keys.Deleting) > 0 {
		e.AskDelete()
	}
	return db, nil
}

func openFS(opts *options) error {
	subFS, err := opts.FS.Sub(opts.dirname)
	opts.FS = subFS
	return err
}
