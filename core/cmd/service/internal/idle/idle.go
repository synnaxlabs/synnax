// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package idle starts an update that waits once the Core records nothing.
package idle

import (
	"context"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/installation"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
)

const (
	// idleTime is how long a stop of the Core must interrupt nothing before the Core
	// starts an update that waits.
	idleTime = 30 * time.Second
	interval = 5 * time.Second
	// retryInterval gives the updater time to stop the Core. The updater can also find
	// that something records again, and then the update waits on.
	retryInterval = time.Minute
)

// Config is the configuration of Watch.
type Config struct {
	// Instrumentation logs each start of an update, and each error.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// StateDir is the state folder, which shows an update that waits.
	//
	// [REQUIRED]
	StateDir string
	// Idle returns how long a stop of the Core has interrupted nothing.
	//
	// [REQUIRED]
	Idle func() time.Duration
	// Resume starts the update that waits, and does not wait for it. The updater stops
	// the Core, so it must not end with this process.
	//
	// [REQUIRED]
	Resume func(context.Context) error
	// Clock paces the looks.
	//
	// [REQUIRED]
	Clock xtime.Clock
}

// Watch starts an update that waits each time the Core is idle for 30 seconds. It
// returns when ctx is done.
func Watch(ctx context.Context, cfg Config) {
	wait := interval
	for {
		due := make(chan struct{})
		timer := cfg.Clock.RunAt(cfg.Clock.Now().Add(wait), func() { close(due) })
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-due:
		}
		wait = interval
		if cfg.Idle() < idleTime {
			continue
		}
		update, err := installation.ReadUpdate(cfg.StateDir)
		if err == nil &&
			(update == nil || update.Phase != installation.UpdatePhaseWaiting) {
			continue
		}
		wait = retryInterval
		// The updater cannot work during a move of the data, which can take hours.
		if err == nil && installation.CheckMove(cfg.StateDir) != nil {
			continue
		}
		if err == nil {
			cfg.L.Info("nothing records, so the update that waits starts")
			err = cfg.Resume(ctx)
		}
		if err != nil {
			cfg.L.Warn("failed to start the update that waits", zap.Error(err))
		}
	}
}
