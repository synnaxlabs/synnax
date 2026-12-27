// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package updater updates an installed Core, and undoes an update. It replaces the
// binary of the Core, and reaches the service and the operating system through the
// functions of a Config. It shows each step in the state folder of the service.
package updater

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// Config is the Core that an Updater changes, and how it reaches the service.
type Config struct {
	// Installation is the installed Core. Its Data is empty when no service runs the
	// Core. For an undo, its Binary is empty when the data belongs to another Core.
	//
	// [REQUIRED]
	Installation installation.Installation
	// StateDir is the state folder of the service, which shows the change.
	//
	// [OPTIONAL] - Empty when the service has none.
	StateDir string
	// Stop stops the service and waits until the Core exits.
	//
	// [OPTIONAL] - Required with a service.
	Stop func() error
	// Start starts the service, and writes each step of the start to the writer. With a
	// StateDir, it waits until the Core serves, and returns why the Core does not.
	//
	// [OPTIONAL] - Required with a service.
	Start func(context.Context, io.Writer) error
	// FinishUndo makes the computer fit the given version, which an undo put back.
	//
	// [OPTIONAL] - Required with a service.
	FinishUndo func(ctx context.Context, w io.Writer, version string) error
	// CheckSignature returns an error when Synnax did not sign the binary at a path for
	// this operating system.
	//
	// [OPTIONAL] - Required for a File that must be signed.
	CheckSignature func(ctx context.Context, path string) error
	// Release sets where the releases are, and the keys that check them.
	//
	// [OPTIONAL] - Required for Release.
	Release release.Config
	// Timeout is how long a service with no StateDir can take to commit an update.
	//
	// [OPTIONAL] - Defaults to 0, which takes only one look.
	Timeout time.Duration
	// Detached is whether nobody reads Out and the errors, as for a process that the
	// Core starts. An update then shows also a failure before its first step in the
	// state folder. It never replaces an update that waits, and changes nothing while
	// another updater works.
	//
	// [OPTIONAL] - Defaults to false.
	Detached bool
	// Out gets a line for each step.
	//
	// [REQUIRED]
	Out io.Writer
}

// Updater changes the version of an installed Core.
type Updater struct{ cfg Config }

// New returns an Updater for the Core of cfg.
func New(cfg Config) Updater { return Updater{cfg: cfg} }

// lockFile keeps two updaters apart. It is in the folder of the service, beside the
// state folder.
const lockFile = "update.lock"

// lock keeps every other change of the Core out until the caller closes the result. It
// does nothing for a service with no state folder.
func (u Updater) lock() (io.Closer, error) {
	if u.cfg.StateDir == "" {
		return io.NopCloser(nil), nil
	}
	path := filepath.Join(filepath.Dir(u.cfg.StateDir), lockFile)
	// Only the owner can open the file, because a user who can open it can lock it.
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		err = errors.Combine(f.Close(), xfs.OwnByAdmins(path))
	}
	var held io.Closer
	if err == nil {
		held, err = vfs.Default.Lock(path)
	}
	if errors.Is(err, fs.ErrPermission) {
		return nil, err
	}
	return held, errors.Wrap(err, "another update or undo is in progress")
}

// change is one update or undo in progress.
type change struct {
	Config
	out *errWriter
	// update is what the state folder shows.
	update installation.Update
	// recordErr is the first error that kept the state folder from showing the change.
	recordErr error
	// last is the update that the state folder showed before the change, if any.
	last *installation.Update
	// why is why the update failed, for the state folder of a Core that refuses the
	// version from now on. It names no command, because the management tool and the
	// Console have their own ways to allow the version again.
	why string
	// backup is the name of the newest backup of the data before the change, if any.
	backup string
	// back is the older version that the change put back, if any.
	back string
}

func (u Updater) begin(update installation.Update) *change {
	return &change{Config: u.cfg, out: &errWriter{w: u.cfg.Out}, update: update}
}

// step shows that the change reached s.
func (c *change) step(s installation.UpdateStep) {
	c.update.Phase, c.update.Step = installation.UpdatePhaseRunning, s
	c.keep(c.record())
}

// record writes the change to the state folder.
func (c *change) record() error {
	if c.StateDir == "" {
		return nil
	}
	return errors.Wrap(
		installation.WriteUpdate(c.StateDir, c.update),
		"failed to show the update in the management tool",
	)
}

// keep stores err when it is the first one for recordErr. The state folder only shows
// the change, so such an error must not stop the change half way.
func (c *change) keep(err error) {
	if c.recordErr == nil {
		c.recordErr = err
	}
}

// finish shows the result err of the change, and returns it with the errors that did
// not stop the change.
func (c *change) finish(ctx context.Context, err error) error {
	switch {
	case err != nil:
		c.update.Phase, c.update.Error = installation.UpdatePhaseFailed, new(
			err.Error(),
		)
		c.keep(c.showRefusal(ctx))
	case c.update.Phase != installation.UpdatePhaseWaiting:
		c.update.Phase = installation.UpdatePhaseDone
	default:
		return c.errors(nil)
	}
	c.keep(c.record())
	err = c.errors(err)
	if c.back == "" {
		return err
	}
	// This can remove the state folder, so nothing may write to it from here on.
	return after(err, errors.Wrap(
		c.FinishUndo(ctx, c.out, c.back),
		"failed to remove the management tool",
	))
}

// showRefusal makes the update tell whether the Core refuses its version from now on.
func (c *change) showRefusal(ctx context.Context) error {
	if c.StateDir == "" || c.Installation.Data == "" || c.update.To == nil {
		return nil
	}
	state, err := updateState(ctx, c.Installation.Data, *c.update.To, 0)
	if err != nil || state != storage.UpdateUndone {
		return err
	}
	c.update.Refused = true
	if c.why == "" {
		c.why = *c.update.Error
	}
	c.why, _, _ = strings.Cut(c.why, storage.AdviceMark)
	c.update.Error = &c.why
	return nil
}

func (c *change) errors(err error) error {
	return errors.Combine(errors.Combine(err, c.recordErr), c.out.err)
}

// after returns err with the text of cause, the error that came before it. Each of the
// two can be nil.
func after(cause, err error) error {
	if cause == nil {
		return err
	}
	if err == nil {
		return cause
	}
	return errors.Wrapf(cause, "%s. Before that", err.Error())
}

// say writes lines to the output.
func (c *change) say(lines ...string) { c.out.say(lines...) }

// errWriter keeps the first write error of w and drops each later write. A failed print
// then does not stop a change of the Core service half way.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err == nil {
		_, e.err = e.w.Write(p)
	}
	return len(p), nil
}

func (e *errWriter) say(lines ...string) {
	for _, line := range lines {
		if _, err := fmt.Fprintln(e, line); err != nil {
			e.err = err
		}
	}
}
