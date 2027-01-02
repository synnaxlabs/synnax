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

// ErrPortInUse marks the error of a start that failed because another program holds a
// port of the Core.
var ErrPortInUse = errors.New("another program holds a port of the Core")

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
	case installation.StepServe:
		return "Serving clients."
	default:
		return string(step)
	}
}

// Config is the configuration of a start or a restart of the service.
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
	// Patience is how long a Core can take to begin the restart that a user asks for.
	//
	// [OPTIONAL] - Defaults to 15 seconds.
	Patience time.Duration
}

func (c Config) withDefaults() Config {
	c.Interval = cmp.Or(c.Interval, 250*time.Millisecond)
	c.Quiet = cmp.Or(c.Quiet, time.Minute)
	c.Patience = cmp.Or(c.Patience, 15*time.Second)
	return c
}

// withHint returns an error with text and how to find out more. stateErr is the error
// from the last read of the state, or nil.
func withHint(text string, stateErr error) error {
	text += ". Run `synnax service status` for its last errors"
	if stateErr != nil {
		return errors.Wrap(stateErr, text)
	}
	return errors.New(text)
}

// Launch ends a hold, starts the service, and waits until the Core serves. It writes
// each step of the start to w. When the Core stops first, Launch returns the cause,
// marked with ErrPortInUse for a port that another program holds. When a hold is on and
// the user may not end it, it returns the error of CheckHold. While a move of the data
// needs the Core stopped, Launch changes nothing, because the move starts it itself.
func Launch(ctx context.Context, w io.Writer, cfg Config) error {
	if err := installation.CheckSwitch(cfg.Dir); err != nil {
		return err
	}
	if err := endHold(w, cfg.Dir, cfg.Gate); err != nil {
		held, heldErr := Held(cfg.Dir, cfg.Gate)
		switch {
		case held == nil || heldErr != nil:
			return err
		case errors.Is(err, fs.ErrPermission):
			return holdError(*held)
		default:
			return errors.Wrap(err, holdError(*held).Error())
		}
	}
	return start(ctx, w, cfg)
}

// Restart stops the Core with stop, then starts it and waits until it serves, as Launch
// does. When CheckRestart refuses, it changes nothing and returns that error.
//
// A Restart that fails leaves no hold. When stop fails, Restart does not start the
// Core. When the start fails, the Core is stopped and any user can start it.
func Restart(
	ctx context.Context,
	w io.Writer,
	stop func() error,
	cfg Config,
) error {
	if err := CheckRestart(cfg.Dir, cfg.Gate); err != nil {
		return err
	}
	if err := stop(); err != nil {
		return errors.Wrap(err, "the Core did not stop, so it did not start again")
	}
	// Another administrator can put a hold on the Core during the stop.
	return Start(ctx, w, cfg)
}

// Relaunch is Restart for an administrator. It first ends held, the hold that
// CheckRelaunch returned. Under a hold that began later, or when CheckRelaunch refuses,
// it changes nothing and returns an error.
func Relaunch(
	ctx context.Context,
	w io.Writer,
	held *installation.Hold,
	stop func() error,
	cfg Config,
) error {
	now, err := CheckRelaunch(cfg.Dir, cfg.Gate)
	if err != nil {
		return err
	}
	if held != nil && now != nil && *now == *held {
		if err = endHold(w, cfg.Dir, cfg.Gate); err != nil {
			return err
		}
	}
	return Restart(ctx, w, stop, cfg)
}

// Start is Launch for a start that no person asked for. While the start is off, it
// changes nothing and returns the error of CheckStart.
func Start(ctx context.Context, w io.Writer, cfg Config) error {
	if err := CheckStart(cfg.Dir, cfg.Gate); err != nil {
		return err
	}
	return start(ctx, w, cfg)
}

// start starts the service and waits until the Core serves.
func start(ctx context.Context, w io.Writer, cfg Config) error {
	began := telem.NewTimeStamp(time.Now())
	if err := cfg.Start(); err != nil {
		return err
	}
	return awaitServe(ctx, w, cfg.withDefaults(), began)
}

// awaitServe waits until the Core that started at began serves.
func awaitServe(
	ctx context.Context,
	w io.Writer,
	cfg Config,
	began telem.TimeStamp,
) error {
	var step installation.Step
	moved := time.Now()
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		// Another version can have written a state that this one cannot read, so an
		// error counts as no state until the Core that starts writes its own.
		state, stateErr := stateSince(cfg.Dir, began)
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
			return withHint(
				fmt.Sprintf(
					"the start of the Core shows no progress for %s",
					cfg.Quiet,
				),
				stateErr,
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
	if state == nil || state.Phase != installation.PhaseFailed || state.Cause == nil {
		return withHint("the Core stopped before it was ready", err)
	}
	err = errors.Newf(
		"the Core did not start: %s",
		installation.Printable(state.Cause.Base().Message),
	)
	if _, ok := state.Cause.Variant.(installation.PortInUseCause); ok {
		return errors.Mark(err, ErrPortInUse)
	}
	return err
}
