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
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/set"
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
	e, recovered, err := openEngine(o, changes.Notify)
	if err != nil {
		return nil, err
	}
	db := &DB{
		options:        o,
		closed:         &atomic.Bool{},
		historyChanges: changes,
		engine:         e,
		scan:           make(chan struct{}, 1),
	}
	db.mu.skippedDirs = set.New[channel.Key]()
	db.mu.removeFailed = make(map[channel.Key]error)
	db.mu.removed = make(chan struct{})
	if err = db.loadChannels(recovered); err != nil {
		return nil, errors.Join(err, db.Close(ctx))
	}
	if len(db.mu.deleting) > 0 {
		e.askDelete()
	}
	return db, nil
}

func openFS(opts *options) error {
	subFS, err := opts.fs.Sub(opts.dirname)
	opts.fs = subFS
	return err
}
