// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package updater

import (
	"context"
	"fmt"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// ErrNotWaiting is returned when no update waits until nothing records.
var ErrNotWaiting = errors.Wrap(query.ErrNotFound, "no update waits")

// wait keeps the binary at staged, which is Core to, for Resume.
func (c *change) wait(staged, to string) error {
	waiting := c.Installation.Waiting()
	if err := rename(staged, waiting); err != nil {
		return err
	}
	c.update.Phase = installation.UpdatePhaseWaiting
	// Nothing would ever install a binary that the state folder does not name.
	if err := c.record(); err != nil {
		return errors.Combine(err, removeBinary(waiting))
	}
	c.say(fmt.Sprintf(
		"Core %s waits until nothing records. To end the wait, run `synnax update "+
			"cancel`.",
		to,
	))
	return nil
}

// waiting returns the update that waits, or ErrNotWaiting.
func (u Updater) waiting() (installation.Update, error) {
	if u.cfg.StateDir == "" {
		return installation.Update{}, ErrNotWaiting
	}
	update, err := installation.ReadUpdate(u.cfg.StateDir)
	if err != nil {
		return installation.Update{}, err
	}
	if update == nil || update.Phase != installation.UpdatePhaseWaiting {
		return installation.Update{}, ErrNotWaiting
	}
	return *update, nil
}

// Resume installs the update that waits, as File does, and returns ErrNotWaiting when
// none waits. With whenIdle, it does nothing while something records. After any other
// result, the update no longer waits.
func (u Updater) Resume(ctx context.Context, whenIdle bool) (err error) {
	lock, err := u.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	update, err := u.waiting()
	if err != nil {
		return err
	}
	inst := u.cfg.Installation
	if update.From, err = version.OfBinary(ctx, inst.Binary); err != nil {
		return err
	}
	c := u.begin(update)
	ok := false
	to, err := version.OfBinary(ctx, inst.Waiting())
	if err == nil {
		// Another program can have updated the Core since the wait began.
		ok, err = c.check(ctx, to)
	}
	if ok && whenIdle {
		// Something can record again since the Core asked for the update.
		if busy, err := records(u.cfg.StateDir); busy || err != nil {
			return err
		}
	}
	c.update.Phase = installation.UpdatePhaseRunning
	defer func() {
		err = c.finish(ctx, errors.Combine(err, removeBinary(inst.Waiting())))
	}()
	if !ok || err != nil {
		return err
	}
	return c.install(ctx, inst.Waiting(), to)
}

// records reports whether a stop of the Core with the state folder dir would interrupt
// something.
func records(dir string) (bool, error) {
	state, err := installation.ReadState(dir)
	if err != nil || state == nil || len(state.Activities) == 0 {
		return false, err
	}
	return state.Live()
}

// Cancel removes the update that waits. It returns ErrNotWaiting when none waits.
func (u Updater) Cancel() (err error) {
	lock, err := u.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	update, err := u.waiting()
	if err != nil {
		return err
	}
	if err = u.cfg.Installation.RemoveUpdate(u.cfg.StateDir); err != nil {
		return err
	}
	c := u.begin(update)
	c.say("Canceled the update.")
	return c.errors(nil)
}
