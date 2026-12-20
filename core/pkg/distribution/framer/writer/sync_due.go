// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"sync"

	"github.com/synnaxlabs/cesium"
)

// serveSyncDue starts one goroutine for each Cesium writer of the session that syncs
// the writer each time its SyncDue channel fires, so the work that only a Sync releases
// does not wait for the next sync of the session. Each goroutine stops when ctx ends or
// a sync fails: a failed sync breaks the writer, so the next call of the session
// returns its error, and a closed writer returns cesium.ErrWriterClosed. The returned
// stop ends every goroutine and waits for them.
func (s *session) serveSyncDue(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, w := range s.writers() {
		if due := w.SyncDue(); due != nil {
			wg.Go(func() { syncOnDue(ctx, w, due) })
		}
	}
	return func() {
		cancel()
		wg.Wait()
	}
}

// writers returns the shared writer of the session, or the own writer of each handle.
func (s *session) writers() []*cesium.Writer {
	if s.w != nil {
		return []*cesium.Writer{s.w}
	}
	ws := make([]*cesium.Writer, 0, len(s.ws))
	for _, c := range s.ws {
		if c.own != nil {
			ws = append(ws, c.own)
		}
	}
	return ws
}

func syncOnDue(ctx context.Context, w *cesium.Writer, due <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-due:
			if err := w.Sync(ctx); err != nil {
				return
			}
		}
	}
}
