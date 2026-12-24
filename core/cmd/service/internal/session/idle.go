// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"context"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/installation"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
)

const (
	// IdleTime is how long a stop of the Core must interrupt nothing before the Core
	// starts an update that waits.
	IdleTime     = 30 * time.Second
	idleInterval = 5 * time.Second
	// retryInterval gives the updater time to stop the Core. The updater can also find
	// that something records again, and then the update waits on.
	retryInterval = time.Minute
)

// IdleConfig is the configuration of ResumeWhenIdle. Each field is required.
type IdleConfig struct {
	alamos.Instrumentation
	// StateDir is the state folder, which shows an update that waits.
	StateDir string
	// Idle returns how long a stop of the Core has interrupted nothing.
	Idle func() time.Duration
	// Resume starts the update that waits, and does not wait for it. The updater stops
	// the Core, so it must not end with this process.
	Resume func(context.Context) error
	// Clock paces the looks.
	Clock xtime.Clock
}

// ResumeWhenIdle starts an update that waits each time the Core is idle for IdleTime.
// It returns when ctx is done.
func ResumeWhenIdle(ctx context.Context, cfg IdleConfig) {
	wait := idleInterval
	for {
		due := make(chan struct{})
		timer := cfg.Clock.RunAt(cfg.Clock.Now().Add(wait), func() { close(due) })
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-due:
		}
		wait = idleInterval
		if cfg.Idle() < IdleTime {
			continue
		}
		update, err := installation.ReadUpdate(cfg.StateDir)
		if err == nil &&
			(update == nil || update.Phase != installation.UpdatePhaseWaiting) {
			continue
		}
		wait = retryInterval
		if err == nil {
			cfg.L.Info("nothing records, so the update that waits starts")
			err = cfg.Resume(ctx)
		}
		if err != nil {
			cfg.L.Warn("failed to start the update that waits", zap.Error(err))
		}
	}
}
