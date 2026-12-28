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
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
)

// ErrNotWaiting is returned when no update waits until nothing records.
var ErrNotWaiting = errors.Wrap(query.ErrNotFound, "no update waits")

// wait shows that the binary at Waiting, which is Core to, waits for Resume.
func (c *change) wait(to string) error {
	c.update.Phase = installation.UpdatePhaseWaiting
	// Nothing would ever install a binary that the state folder does not name.
	if err := c.record(); err != nil {
		return errors.Combine(err, xfs.RemoveFile(c.Installation.Waiting()))
	}
	c.say(fmt.Sprintf(
		"Core %s waits until nothing records. To end the wait, run `synnax update "+
			"cancel`.",
		to,
	))
	return nil
}

// last returns the update that the state folder shows, or nil when it shows none.
func (u Updater) last() (*installation.Update, error) {
	if u.cfg.StateDir == "" {
		return nil, nil
	}
	return installation.ReadUpdate(u.cfg.StateDir)
}

// waiting returns the update that waits, or ErrNotWaiting.
func (u Updater) waiting() (installation.Update, error) {
	update, err := u.last()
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
	c := u.begin(update)
	ok, to := false, ""
	from, err := version.OfBinary(ctx, inst.Binary)
	if err == nil {
		c.update.From = from
		to, err = version.OfBinary(ctx, inst.Waiting())
	}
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
		err = c.finish(ctx, errors.Combine(err, xfs.RemoveFile(inst.Waiting())))
	}()
	if !ok || err != nil {
		return err
	}
	return c.install(ctx, inst.Waiting(), to)
}

// followInterval is the time between two looks at an update of the service.
const followInterval = 250 * time.Millisecond

// HandOver makes the service install the update that waits, with ask, and follows the
// update until it ends. The update runs in a process of the service, so it goes on when
// this process ends. HandOver returns ErrNotWaiting when no update waits, and the error
// of an update that fails.
//
// HandOver returns nil before the update ends when something records, because the
// update then waits on, and when ctx is done.
func (u Updater) HandOver(ctx context.Context, ask func() error) error {
	update, err := u.waiting()
	if err != nil {
		return err
	}
	c, to := u.begin(update), lo.FromPtr(update.To)
	busy, err := records(u.cfg.StateDir)
	if busy || err != nil {
		return err
	}
	if err = ask(); err != nil {
		return err
	}
	c.say(fmt.Sprintf("Nothing records, so the update to Core %s starts.", to))
	ticker := time.NewTicker(followInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			c.say("The update goes on. The Synnax Core window shows its steps.")
			return c.errors(nil)
		case <-ticker.C:
		}
		now, err := installation.ReadUpdate(u.cfg.StateDir)
		if err != nil {
			return err
		}
		if now == nil {
			return ErrNotWaiting
		}
		switch now.Phase {
		case installation.UpdatePhaseDone:
			c.say(fmt.Sprintf("Updated to Core %s.", to))
			return c.errors(nil)
		case installation.UpdatePhaseFailed:
			return errors.New(lo.FromPtr(now.Error))
		case installation.UpdatePhaseWaiting:
			// Something can record again since the look above.
			if busy, err = records(u.cfg.StateDir); busy || err != nil {
				return err
			}
		case installation.UpdatePhaseRunning:
		default:
			return errors.Newf("the update has the unknown phase %s", now.Phase)
		}
	}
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
