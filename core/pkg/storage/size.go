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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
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

// sizeWatch measures the files of the time-series engine.
type sizeWatch struct {
	ins   alamos.Instrumentation
	ts    *cesium.DB
	clock xtime.Clock
	// size is the last measure, or nil before the first.
	size atomic.Pointer[telem.Size]
}

func newSizeWatch(cfg LayerConfig, ts *cesium.DB) *sizeWatch {
	return &sizeWatch{
		ins:   cfg.Instrumentation,
		ts:    ts,
		clock: cmp.Or(cfg.Clock, xtime.Real),
	}
}

// run measures the files on an interval until ctx ends.
func (w *sizeWatch) run(ctx context.Context) error {
	due := make(chan struct{}, 1)
	failed := false
	for {
		start := w.clock.Now()
		size, err := w.ts.DiskSize(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err == nil {
			w.size.Store(&size)
		} else if !failed {
			w.ins.L.Error("failed to measure the size of the telemetry", zap.Error(err))
		}
		failed = err != nil
		now := w.clock.Now()
		timer := w.clock.RunAt(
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
