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
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xtime "github.com/synnaxlabs/x/time"
)

// syncer is the state of the background sync of a session.
type syncer struct {
	clock xtime.Clock
	// last is the time of the last wake, or of the start.
	last time.Time
	// timer wakes the sync once the persist interval passes after last, so an auto
	// commit that no later call follows still syncs. It is nil when no wake is due.
	timer xtime.Timer
	// wake is nil in a session that syncs every commit.
	wake chan struct{}
	// err holds the first error of a sync that the session did not return yet.
	err atomic.Pointer[error]
}

// schedule wakes the sync now when interval has passed since last, or else sets timer
// to wake it when it passes.
func (y *syncer) schedule(interval time.Duration) {
	now, next := y.clock.Now(), y.last.Add(interval)
	if y.timer != nil {
		if now.Before(next) {
			return
		}
		// The timer woke the sync at next, or is about to.
		y.timer = nil
		y.last, next = next, next.Add(interval)
	}
	if now.Before(next) {
		y.timer = y.clock.RunAt(next, y.wakeNow)
		return
	}
	y.last = now
	y.wakeNow()
}

// wakeNow wakes the sync. A sync that is already woken stays woken once.
func (y *syncer) wakeNow() {
	select {
	case y.wake <- struct{}{}:
	default:
	}
}

// takeErr returns the kept error of a sync and clears it, or nil.
func (y *syncer) takeErr() error {
	if err := y.err.Swap(nil); err != nil {
		return *err
	}
	return nil
}

// syncsLater reports whether the session syncs its auto commits in the background, once
// each persist interval. Otherwise it syncs every commit.
func (s *session) syncsLater() bool {
	return *s.cfg.EnableAutoCommit && s.cfg.AutoIndexPersistInterval > 0
}

// serveSyncs starts the background sync of the session. It syncs the Cesium writer each
// time its SyncDue channel fires, so the work that only a Sync releases does not wait
// for the next sync of the session, and each time syncer wakes it. The session returns
// the error of a failed background sync at its next call, or at its close. The returned
// stop ends the background sync and waits for it.
func (s *session) serveSyncs(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	if s.syncsLater() {
		s.syncer.wake = make(chan struct{}, 1)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.syncOn(ctx, s.w.SyncDue())
	}()
	return func() {
		if s.syncer.timer != nil {
			s.syncer.timer.Stop()
		}
		cancel()
		<-done
	}
}

// syncOn syncs the Cesium writer at each receive from due or wake until ctx ends. It
// keeps the first error that the session did not return yet. It keeps a loss even after
// ctx ended, since the sync took the loss from its member. It drops the end of ctx, and
// the error of a closed writer, which the session already returned.
func (s *session) syncOn(ctx context.Context, due <-chan struct{}) {
	for {
		var err error
		select {
		case <-ctx.Done():
			return
		case <-due:
			err = s.w.Sync(ctx)
		case <-s.syncer.wake:
			err = s.syncWriter(ctx)
		}
		ended := ctx.Err() != nil && errors.Is(err, ctx.Err())
		if errors.Is(err, errLost) ||
			(err != nil && !ended && !errors.Is(err, cesium.ErrWriterClosed)) {
			s.syncer.err.CompareAndSwap(nil, &err)
		}
	}
}

// maybeSync syncs the Cesium writer on every commit unless syncsLater. It then wakes
// the background sync at most once each persist interval, and does not wait for it: at
// once when the interval has passed since the last wake, else when it passes. It first
// returns the error of a failed background sync. A sync of a writer of data against
// stored stamps ends with the error of ctx when ctx ends first.
func (s *session) maybeSync(ctx context.Context) error {
	if err := s.syncer.takeErr(); err != nil {
		return err
	}
	if s.syncsLater() {
		s.syncer.schedule(s.cfg.AutoIndexPersistInterval.Duration())
		return nil
	}
	return s.syncWriter(ctx)
}

// syncWriter syncs the Cesium writer, and returns the loss of samples of the session
// that another session recorded.
func (s *session) syncWriter(ctx context.Context) error {
	if err := s.w.Sync(ctx); err != nil {
		return err
	}
	return s.takeLost()
}

// takeLost returns the loss of samples of the session on each of its groups, and clears
// it.
func (s *session) takeLost() error {
	var err error
	for _, c := range s.ws {
		err = errors.Join(err, c.member.takeLost())
	}
	return err
}
