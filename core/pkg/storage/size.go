// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"cmp"
	"context"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
)

const (
	sizeInterval = time.Minute
	// sizeRest is the wait between two measures as a multiple of the time of the last
	// one, so that the measures of a store with many files take 1% of one CPU.
	sizeRest = 100
)

// Space is how the disk that holds the telemetry is used.
type Space struct {
	// Telemetry is the disk space of the files of the time-series store.
	Telemetry telem.Size
	// Free is the free space of the disk.
	Free telem.Size
	// Total is the size of the disk.
	Total telem.Size
	// Reserve is the free space at which the Core stops saving, or 0 when it never
	// stops.
	Reserve telem.Size
}

// sizeWatch measures the files of the time-series engine.
type sizeWatch struct {
	cfg LayerConfig
	fs  vfs.FS
	dir string
	// size is the last measure, or nil before the first.
	size atomic.Pointer[telem.Size]
}

// run measures the files of ts on an interval until ctx ends.
func (w *sizeWatch) run(ctx context.Context, ts *cesium.DB) error {
	clock := cmp.Or(w.cfg.Clock, xtime.Real)
	due := make(chan struct{}, 1)
	failed := false
	for {
		start := clock.Now()
		err := w.measure(ctx, ts)
		if err != nil && !failed && ctx.Err() == nil {
			w.cfg.L.Error(
				"failed to measure the size of the telemetry",
				zap.Error(err),
			)
		}
		failed = err != nil
		now := clock.Now()
		timer := clock.RunAt(
			now.Add(max(sizeInterval, sizeRest*now.Sub(start))),
			func() { due <- struct{}{} },
		)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-due:
		}
	}
}

func (w *sizeWatch) measure(ctx context.Context, ts *cesium.DB) error {
	size, err := ts.DiskSize(ctx)
	if err != nil {
		return err
	}
	w.size.Store(&size)
	if w.cfg.SpaceHandler == nil || *w.cfg.InMemory {
		return nil
	}
	usage, err := w.fs.GetDiskUsage(w.dir)
	if err != nil {
		return errors.Wrap(err, "failed to read the free space of the disk")
	}
	w.cfg.SpaceHandler(Space{
		Telemetry: size,
		Free:      telem.Size(usage.AvailBytes),
		Total:     telem.Size(usage.TotalBytes),
		Reserve:   telem.Size(diskReserve(w.cfg, usage)),
	})
	return nil
}
