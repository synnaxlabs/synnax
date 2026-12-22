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
	"github.com/synnaxlabs/x/errors"
)

// serveSyncs starts one background sync for each Cesium writer of the session. It syncs
// the writer each time its SyncDue channel fires, so the work that only a Sync releases
// does not wait for the next sync of the session, and each time wakeSyncs wakes it. The
// session returns the error of a failed background sync at its next call, or at its
// close. The returned stop ends every background sync and waits for them.
func (s *session) serveSyncs(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wakes := s.autoCommit && s.persistInterval > 0
	for _, w := range s.writers() {
		var wake chan struct{}
		if wakes {
			wake = make(chan struct{}, 1)
			s.wakes = append(s.wakes, wake)
		}
		if due := w.SyncDue(); due != nil || wake != nil {
			wg.Go(func() { s.syncOn(ctx, w, due, wake) })
		}
	}
	return func() {
		if s.syncTimer != nil {
			s.syncTimer.Stop()
		}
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

// syncOn syncs w at each receive from due or wake until ctx ends. A wake of the shared
// writer also runs the bookkeeping of syncShared. It keeps the first error that the
// session did not return yet. It keeps a loss even after ctx ended, since the sync took
// the loss from its member. It drops the end of ctx, and the error of a closed writer,
// which the session already returned.
func (s *session) syncOn(
	ctx context.Context,
	w *cesium.Writer,
	due, wake <-chan struct{},
) {
	for {
		var err error
		select {
		case <-ctx.Done():
			return
		case <-due:
			err = w.Sync(ctx)
		case <-wake:
			if s.w != nil {
				err = s.syncShared(ctx)
			} else {
				err = w.Sync(ctx)
			}
		}
		ended := ctx.Err() != nil && errors.Is(err, ctx.Err())
		if errors.Is(err, errLost) ||
			(err != nil && !ended && !errors.Is(err, cesium.ErrWriterClosed)) {
			s.syncErr.CompareAndSwap(nil, &err)
		}
	}
}

// wakeSyncs wakes the background sync of each Cesium writer of the session. A sync
// that is already woken stays woken once.
func (s *session) wakeSyncs() {
	for _, wake := range s.wakes {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// takeSyncErr returns the kept error of a background sync and clears it, or nil.
func (s *session) takeSyncErr() error {
	if err := s.syncErr.Swap(nil); err != nil {
		return *err
	}
	return nil
}
