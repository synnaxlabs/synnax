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
	"io"
	"os"
	"runtime"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
)

// request is a new Core that someone asked for.
type request struct {
	// to is the version, or is empty when only the binary tells it.
	to string
	// whenIdle is whether the update waits until nothing records.
	whenIdle bool
	// stage writes the new binary to path, checks where it comes from, and returns its
	// version.
	stage func(ctx context.Context, c *change, path string) (string, error)
}

// Release updates the Core to version to, which it downloads from the Synnax releases
// and checks against its Ed25519 and ML-DSA signatures. See File for the update.
func (u Updater) Release(ctx context.Context, to string, whenIdle bool) error {
	if !version.Valid(to) {
		return errors.Mark(
			errors.Newf("%s is not a Core version, such as 0.61.0.", to),
			validate.ErrValidation,
		)
	}
	return u.update(ctx, request{to: to, whenIdle: whenIdle, stage: func(
		ctx context.Context,
		c *change,
		path string,
	) (string, error) {
		return to, c.download(ctx, to, path)
	}})
}

// File is a Core binary that a person has.
type File struct {
	// Name names the binary in an error.
	Name string
	// Content gives the binary. File copies it, and checks and runs only the copy.
	Content io.Reader
	// Signed is whether the binary must have the code signature of Synnax for this
	// operating system. An unsigned binary then does not run.
	Signed bool
}

// File updates the Core to the binary in f.
//
// With a service, it stops the Core, replaces its binary, starts it, and waits until
// the new Core commits the update. When the new Core fails, File puts the old Core
// back, starts it, and returns an error. When only another program on its port keeps
// the new Core from serving, the update stays, and File prints the cause. With no
// service, it only replaces the binary. It does nothing when the version is already
// installed. With whenIdle, it only keeps the checked binary for Resume.
func (u Updater) File(ctx context.Context, f File, whenIdle bool) error {
	return u.update(ctx, request{whenIdle: whenIdle, stage: func(
		ctx context.Context,
		c *change,
		path string,
	) (string, error) {
		if err := writeBinary(path, f.Content); err != nil {
			return "", err
		}
		if f.Signed {
			if err := c.CheckSignature(ctx, path); err != nil {
				return "", errors.Wrapf(err, "%s is not a signed Core", f.Name)
			}
		}
		to, err := version.OfBinary(ctx, path)
		return to, errors.Wrapf(
			err,
			"%s is not a Core binary for this computer",
			f.Name,
		)
	}})
}

func (u Updater) update(ctx context.Context, r request) (err error) {
	if r.whenIdle && u.cfg.StateDir == "" {
		return errors.Mark(
			errors.New(
				"Only the Core service of Windows and macOS can wait with an update.",
			),
			validate.ErrValidation,
		)
	}
	lock, err := u.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	c := u.begin(installation.Update{
		// The updater is the installed Core, unless a person starts another one.
		From:     version.Get(),
		WhenIdle: r.whenIdle,
		Step:     installation.UpdateStepDownload,
	})
	if c.last, err = u.last(); err != nil {
		if u.cfg.Detached {
			// The file can hold an update that waits.
			return err
		}
		// An update by a person replaces a file that does not read.
		c.last = nil
	}
	waits := c.last != nil && c.last.Phase == installation.UpdatePhaseWaiting
	if u.cfg.Detached && waits {
		// The person who asked for the other update did not give it up.
		return errors.New("another update waits until nothing records")
	}
	if ok, err := c.prepareVersion(ctx, r.to); !ok || err != nil {
		// The management tool offers to allow a version that the Core refuses, so it
		// must show that one again.
		if !u.cfg.Detached && (c.why == "" || waits) {
			return c.errors(err)
		}
		if err == nil {
			err = errors.Newf(
				"Core %s is already installed. Restart the Core to use it.",
				r.to,
			)
		}
		return c.finish(ctx, err)
	}
	return c.do(ctx, r, waits)
}

// prepareVersion finds the version of the installed Core, and checks that it can update
// to Core to. It returns false, after it prints why, when Core to is already installed.
// It checks nothing when to is empty.
func (c *change) prepareVersion(ctx context.Context, to string) (bool, error) {
	if to != "" {
		c.update.To = &to
	}
	from, err := version.OfBinary(ctx, c.Installation.Binary)
	if err != nil {
		return false, err
	}
	c.update.From = from
	if to == "" {
		return true, nil
	}
	return c.check(ctx, to)
}

// do gets the binary of r, and installs it or lets it wait. waits is whether an update
// waits already. That one stays until r has a checked binary to replace it.
func (c *change) do(ctx context.Context, r request, waits bool) (err error) {
	inst := c.Installation
	if !waits {
		c.step(installation.UpdateStepDownload)
	}
	defer func() {
		err = errors.Combine(err, xfs.RemoveFile(inst.New()))
		if waits {
			err = c.errors(err)
		} else {
			err = c.finish(ctx, err)
		}
	}()
	if !waits {
		if err = xfs.RemoveFile(inst.Waiting()); err != nil {
			return err
		}
	}
	if ok, err := c.prepare(ctx, r); !ok || err != nil {
		return err
	}
	to := *c.update.To
	if r.whenIdle {
		if err = rename(inst.New(), inst.Waiting()); err != nil {
			return err
		}
		waits = false
		return c.wait(to)
	}
	if err = xfs.RemoveFile(inst.Waiting()); err != nil {
		return err
	}
	waits = false
	return c.install(ctx, inst.New(), to)
}

// prepare stages the binary of r at New, and checks it. It returns false, after it
// prints why, when that Core is already installed.
func (c *change) prepare(ctx context.Context, r request) (bool, error) {
	to, err := r.stage(ctx, c, c.Installation.New())
	if err != nil {
		return false, err
	}
	if r.to != "" {
		return true, nil
	}
	c.update.To = &to
	return c.check(ctx, to)
}

// download writes Core to for this computer from its release to path, checked against
// the signatures of the release.
func (c *change) download(ctx context.Context, to, path string) error {
	c.say(fmt.Sprintf("Downloading Core %s.", to))
	file := release.File{Product: release.Core, Version: to, Platform: hostPlatform()}
	name := file.Name()
	if err := release.Download(ctx, c.Release, file, path); err != nil {
		if errors.Is(err, release.ErrNotFound) {
			return errors.Newf(
				"Core %s has no signed release file %s. Check the version.",
				to,
				name,
			)
		}
		return err
	}
	if err := os.Chmod(path, binaryMode); err != nil {
		return err
	}
	got, err := version.OfBinary(ctx, path)
	if err != nil {
		return errors.Wrapf(
			err,
			"The release file %s does not run on this computer",
			name,
		)
	}
	if got != to {
		return errors.Newf("The release file %s holds Core %s.", name, got)
	}
	return nil
}

func hostPlatform() release.Platform {
	if runtime.GOOS == "darwin" {
		return release.MacOS
	}
	return release.Platform(runtime.GOOS)
}

// check reports whether the installed Core can update to Core to. It returns false,
// after it prints why, when Core to is already installed.
func (c *change) check(ctx context.Context, to string) (bool, error) {
	from := c.update.From
	if version.Compare(to, from) < 0 {
		undo := "run `synnax update undo`"
		if c.StateDir != "" {
			undo = "use the Synnax Core window or " + undo
		}
		return false, errors.Newf(
			"Core %s is older than the installed Core %s. To go back, %s.",
			to,
			from,
			undo,
		)
	}
	if c.Installation.Data == "" {
		if to == from {
			c.say(fmt.Sprintf(
				"Core %s is already installed at %s.",
				to,
				c.Installation.Binary,
			))
		}
		return to != from, nil
	}
	state, err := updateState(ctx, c.Installation.Data, to, 0)
	if err != nil {
		return false, errors.Wrap(err, "failed to open the data of the Core service")
	}
	switch {
	case state == storage.UpdateUndone:
		c.why = fmt.Sprintf("The update to Core %s failed before.", to)
		if l := c.last; l != nil && l.Refused && lo.FromPtr(l.To) == to {
			c.why = lo.FromPtr(l.Error)
		}
		return false, errors.Newf(
			"The update to Core %s failed before. Fix the cause, run `synnax update "+
				"retry`, then update again.",
			to,
		)
	// The pending update still needs the old binary that a replace would overwrite.
	case state == storage.UpdatePending:
		return false, errors.New(
			"An update of the data did not finish. Wait for the Core service to " +
				"finish it, and start the service if it stopped.",
		)
	case to == from:
		c.say(fmt.Sprintf("Core %s is already installed.", to))
		return false, nil
	}
	if c.backup, err = newestBackup(c.Installation.Data); err != nil {
		return false, errors.Wrap(err, "failed to read the backups of the data")
	}
	return true, nil
}

// install replaces the installed Core with the binary at staged, which is Core to, as
// File tells.
func (c *change) install(ctx context.Context, staged, to string) error {
	inst := c.Installation
	replaced := fmt.Sprintf(
		"Replaced Core %s with Core %s at %s.",
		c.update.From,
		to,
		inst.Binary,
	)
	if inst.Data == "" {
		if err := replace(inst, staged); err != nil {
			return err
		}
		c.say(
			replaced,
			"Start the Core. It backs up the data, updates it, and undoes the update "+
				"if it fails.",
		)
		return nil
	}
	c.step(installation.UpdateStepStop)
	c.say("Stopping the Core service.")
	if err := c.Stop(); err != nil {
		return c.startAgain(ctx, err)
	}
	c.step(installation.UpdateStepInstall)
	if err := replace(inst, staged); err != nil {
		return c.startAgain(ctx, err)
	}
	c.say(
		replaced,
		fmt.Sprintf("Starting the Core service. Waiting for Core %s to update the "+
			"data.", to),
	)
	c.step(installation.UpdateStepStart)
	return c.start(ctx, to)
}

// startAgain starts the service after a change that failed with cause. It returns
// cause, with the error of the start.
func (c *change) startAgain(ctx context.Context, cause error) error {
	if err := c.Start(ctx, c.out); err != nil {
		return after(cause, errors.Wrap(err, "the Core did not start again"))
	}
	return cause
}

// start starts the service with the binary of Core to, and waits until Core to commits
// the update. When Core to fails, start puts the old Core back.
func (c *change) start(ctx context.Context, to string) error {
	startErr := c.Start(ctx, c.out)
	// A Core that reports its state commits the update before it serves.
	if startErr == nil && c.StateDir != "" {
		c.say(fmt.Sprintf("Updated to Core %s.", to))
		return nil
	}
	timeout := c.Timeout
	if startErr != nil {
		timeout = 0
	}
	state, err := updateState(ctx, c.Installation.Data, to, timeout)
	if err = errors.Combine(err, ctx.Err()); err != nil {
		return errors.Wrapf(
			err,
			"installed Core %s, but did not see the end of its update. If the Core "+
				"undoes the update, run `synnax update undo` to put back Core %s",
			to,
			c.update.From,
		)
	}
	switch {
	// The old Core needs the same port. Beside a program on only 127.0.0.1, an old Core
	// can start, but the clients of this computer then reach that program.
	case state == storage.UpdateCommitted && errors.Is(startErr, service.ErrPortInUse):
		c.say(
			fmt.Sprintf("Updated to Core %s.", to),
			fmt.Sprintf(
				"Warning: %s. The Core starts by itself once the port is free.",
				startErr,
			),
		)
		return nil
	case startErr != nil, state == storage.UpdateUndone:
		return c.restore(ctx, to, startErr)
	case state == storage.UpdateCommitted:
		c.say(fmt.Sprintf("Updated to Core %s.", to))
		return nil
	default:
		return errors.Newf(
			"Core %s did not finish the update within %s. Check the Core log. If the "+
				"Core undoes the update, run `synnax update undo` to put back Core %s.",
			to,
			timeout,
			c.update.From,
		)
	}
}

// restore puts the old Core back after Core to failed, and starts the service again. It
// returns an error that says the update failed. cause tells why Core to did not start,
// or is nil when it only undid the update.
func (c *change) restore(ctx context.Context, to string, cause error) error {
	c.step(installation.UpdateStepRestore)
	inst, from := c.Installation, c.update.From
	failed := fmt.Sprintf("Core %s failed to update the data and put it back.", to)
	if cause != nil {
		failed = fmt.Sprintf("Core %s did not start.", to)
	}
	c.say(failed + fmt.Sprintf(" Starting Core %s again.", from))
	if err := c.Stop(); err != nil {
		return after(cause, err)
	}
	state, err := updateState(ctx, inst.Data, to, 0)
	// The old Core undoes an update that did not commit by itself. After the commit,
	// clients can reach Core to only while its Driver starts, so an undo loses at most
	// the changes of those seconds.
	if err == nil && state == storage.UpdateCommitted {
		var res storage.Restored
		res, err = undoData(inst.Data, c.backup)
		c.sayMoved(res)
	}
	if err != nil {
		advice := "Run `synnax update undo` as an administrator."
		if errors.Is(err, errNoBackup) {
			advice = "Fix the cause, then start the Core."
		}
		return c.startAgain(ctx, after(cause, errors.Wrapf(
			err,
			"Update to Core %s failed, and the data did not go back to Core %s. %s "+
				"Cause",
			to,
			from,
			advice,
		)))
	}
	// The service can have started Core to again after its error, and Windows does not
	// replace the binary of a Core that runs.
	if err = c.Stop(); err == nil {
		err = rename(inst.Old(), inst.Binary)
	}
	if err != nil {
		return c.startAgain(ctx, after(cause, err))
	}
	c.back = from
	if err = c.Start(ctx, c.out); err != nil {
		return after(cause, errors.Wrapf(
			err,
			"Update to Core %s failed. Core %s is back, but did not start",
			to,
			from,
		))
	}
	return c.failure(ctx, to, cause)
}

// failure returns the error of an update to Core to that failed with cause, once the
// old Core runs again.
func (c *change) failure(ctx context.Context, to string, cause error) error {
	back := fmt.Sprintf("Core %s runs again. ", c.update.From)
	text := fmt.Sprintf(
		"Update to Core %s failed. Core %s runs again.",
		to,
		c.update.From,
	)
	if cause == nil {
		c.why = back + "Find the cause in the Core log."
		return errors.New(text + " Find the cause in the Core log, fix it, and run " +
			"`synnax update retry` before you update again.")
	}
	state, err := updateState(ctx, c.Installation.Data, to, 0)
	if err != nil {
		return after(cause, errors.Wrap(err, text+" The data does not read"))
	}
	if state == storage.UpdateUndone {
		c.why = back + "Cause: " + cause.Error()
		text += " Fix the cause and run `synnax update retry` before you update again."
	}
	return errors.Wrap(cause, text+" Cause")
}
