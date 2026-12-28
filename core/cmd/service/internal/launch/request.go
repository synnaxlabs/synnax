// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package launch starts the Core service and waits until the Core serves, and blocks
// its start with a hold. It works on the state folder of the service, and reaches the
// service manager of the operating system through a Gate and the fields of a Config.
package launch

import (
	"context"
	"io"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// RequestRestart asks for a restart with request, for a user who may not stop the Core,
// and waits until the Core serves again, as Launch does. request does not wait for the
// restart, and cannot tell that the Core refuses it, so RequestRestart fails when the
// Core does not begin it in time. When CheckRestart refuses, RequestRestart asks for
// nothing and returns that error.
func RequestRestart(
	ctx context.Context,
	w io.Writer,
	request func() error,
	cfg Config,
) error {
	cfg = cfg.withDefaults()
	if err := CheckRestart(cfg.Dir, cfg.Gate); err != nil {
		return err
	}
	before, err := installation.ReadState(cfg.Dir)
	if err != nil {
		return err
	}
	began := telem.NewTimeStamp(time.Now())
	if err = request(); err != nil {
		return err
	}
	if err = awaitProcess(ctx, cfg, before); err != nil {
		return err
	}
	return awaitServe(ctx, w, cfg, began)
}

// awaitProcess waits until another process than the one of before writes its state. A
// nil before stands for no process.
func awaitProcess(ctx context.Context, cfg Config, before *installation.State) error {
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	asked := time.Now()
	var stopped time.Time
	for {
		state, err := installation.ReadState(cfg.Dir)
		if err != nil {
			return err
		}
		if state != nil && (before == nil || state.Process != before.Process ||
			state.Started != before.Started) {
			return nil
		}
		serves := false
		if state != nil && state.Phase == installation.PhaseRunning {
			if serves, err = state.Live(); err != nil {
				return err
			}
		}
		switch {
		case serves && time.Since(asked) > cfg.Patience:
			return errors.New(
				"the Core did not restart. Run `synnax service log` to see why",
			)
		case !serves && stopped.IsZero():
			stopped = time.Now()
		case !serves && time.Since(stopped) > cfg.Quiet:
			return withHint("the Core stopped, and it did not start again", nil)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
