// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package launch

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Progress is what a start of the service does.
type Progress uint8

const (
	// ProgressNone is a start with no sign of life since the last look.
	ProgressNone Progress = iota
	// ProgressMoves is a start that goes on.
	ProgressMoves
	// ProgressServes is a Core that serves.
	ProgressServes
	// ProgressStopped is a Core that stopped before it served.
	ProgressStopped
)

// StepText returns what the start of a Core does at step, as a sentence.
func StepText(step installation.Step) string {
	switch step {
	case installation.StepConfig:
		return "Reading the configuration."
	case installation.StepData:
		return "Opening the data. The first start of a new version updates it."
	case installation.StepServices:
		return "Starting the services."
	case installation.StepPort:
		return "Opening the port."
	case installation.StepDriver:
		return "Starting the Driver."
	default:
		return string(step)
	}
}

// Config is the configuration of Launch.
type Config struct {
	// Dir is the state folder.
	//
	// [REQUIRED]
	Dir string
	// Gate ends a hold.
	//
	// [REQUIRED]
	Gate Gate
	// Start asks the operating system to start the service, and does not wait. It does
	// nothing when the service runs.
	//
	// [REQUIRED]
	Start func() error
	// Look returns the progress of the start. It gets the state that the start last
	// wrote, or nil before the first.
	//
	// [REQUIRED]
	Look func(*installation.State) (Progress, error)
	// Interval is the time between two looks.
	//
	// [OPTIONAL] - Defaults to 250 milliseconds.
	Interval time.Duration
	// Quiet is how long a start can show no progress before Launch gives up. A start
	// that goes on has no time limit, because the first start of a new version updates
	// the data.
	//
	// [OPTIONAL] - Defaults to 1 minute.
	Quiet time.Duration
}

const logHint = "Run `synnax service status` as an administrator for its last errors"

// Launch ends a hold, starts the service, and waits until the Core serves. It writes
// each step of the start to w. When the Core stops first, Launch returns the cause.
// When a hold is on and the user may not end it, it returns the error of CheckHold.
func Launch(ctx context.Context, w io.Writer, cfg Config) error {
	if err := endHold(cfg.Dir, cfg.Gate); err != nil {
		held := CheckHold(cfg.Dir)
		switch {
		case held == nil:
			return err
		case errors.Is(err, fs.ErrPermission):
			return held
		default:
			return errors.Wrap(err, held.Error())
		}
	}
	return start(ctx, w, cfg)
}

// Restart stops the Core with stop, then starts it and waits until it serves, as Launch
// does. While a hold is on, it changes nothing and returns the error of CheckHold.
//
// A Restart that fails leaves no hold. When stop fails, Restart does not start the
// Core. When the start fails, the Core is stopped and any user can start it.
func Restart(
	ctx context.Context,
	w io.Writer,
	stop func() error,
	cfg Config,
) error {
	if err := CheckHold(cfg.Dir); err != nil {
		return err
	}
	if err := stop(); err != nil {
		return errors.Wrap(err, "the Core did not stop, so it did not start again")
	}
	// Another administrator can put a hold on the Core during the stop.
	if err := CheckHold(cfg.Dir); err != nil {
		return err
	}
	return start(ctx, w, cfg)
}

// start starts the service and waits until the Core serves.
func start(ctx context.Context, w io.Writer, cfg Config) error {
	cfg.Interval = cmp.Or(cfg.Interval, 250*time.Millisecond)
	cfg.Quiet = cmp.Or(cfg.Quiet, time.Minute)
	began := telem.NewTimeStamp(time.Now())
	if err := cfg.Start(); err != nil {
		return err
	}
	var step installation.Step
	moved := time.Now()
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		state, err := stateSince(cfg.Dir, began)
		if err != nil {
			return err
		}
		progress, err := cfg.Look(state)
		if err != nil {
			return err
		}
		if progress == ProgressServes {
			return nil
		}
		if progress == ProgressStopped {
			return stopError(cfg.Dir, began)
		}
		if progress == ProgressMoves {
			moved = time.Now()
		}
		if time.Since(moved) > cfg.Quiet {
			return errors.Newf(
				"the start of the Core shows no progress for %s. %s",
				cfg.Quiet,
				logHint,
			)
		}
		if state != nil && state.Step != step {
			step = state.Step
			if _, err = fmt.Fprintln(w, StepText(step)); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// stateSince returns the state in the state folder dir, or nil when a Core that ended
// before began wrote it.
func stateSince(dir string, began telem.TimeStamp) (*installation.State, error) {
	state, err := installation.ReadState(dir)
	if err != nil || state == nil || state.Updated.AfterEq(began) {
		return state, err
	}
	if state.Phase == installation.PhaseStopped ||
		state.Phase == installation.PhaseFailed {
		return nil, nil
	}
	if live, err := state.Live(); err != nil || !live {
		return nil, err
	}
	return state, nil
}

// stopError returns why the Core that started at began stopped. It reads the state
// again, because the Core can write its last state after a look.
func stopError(dir string, began telem.TimeStamp) error {
	state, err := stateSince(dir, began)
	if err != nil {
		return err
	}
	if state != nil && state.Phase == installation.PhaseFailed && state.Cause != nil {
		return errors.Newf("the Core did not start: %s", state.Cause.Base().Message)
	}
	return errors.Newf("the Core stopped before it was ready. %s", logHint)
}
