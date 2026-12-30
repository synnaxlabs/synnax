// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package move

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

const (
	// progressInterval is the time between two records of the progress.
	progressInterval = time.Second
	// smallRest is a rest that the Core can stop for.
	smallRest = 64 * telem.Megabyte
)

// Run does the move that Request recorded, and records its progress and its result. It
// copies the data while the Core works, stops the Core for the rest, and starts it with
// the new folder. A Core that did not run starts too, because a full disk can be why.
// Only a Core whose start is off stays stopped. The old folder stays.
//
// When the move fails, Run makes the Core use the old folder again and starts it,
// removes the copy, and returns the error. After a Cancel during the copy, Run removes
// the copy and the record of the move, and returns nil.
func Run(ctx context.Context, cfg Config) (err error) {
	lock, err := installation.Lock(cfg.StateDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	last, err := waiting(cfg.StateDir)
	if err != nil {
		return err
	}
	m := &mover{
		Config: cfg,
		edit: func(_ context.Context, old []byte) ([]byte, error) {
			return setting.WithData(old, last.To)
		},
		made:   []string{last.To},
		record: last,
	}
	return errors.Skip(m.finish(m.run(ctx)), errCanceled)
}

var errCanceled = errors.New("an administrator canceled it")

type mover struct {
	Config
	// edit returns the config data old of the Core, changed for the new folder.
	edit func(ctx context.Context, old []byte) ([]byte, error)
	// undo undoes what edit did outside the new folders. It is nil when that is
	// nothing.
	undo func() error
	// made are the new folders. Each has the marker until the Core can use it.
	made []string
	// moved is whether the config file can name the new folders, so nothing may remove
	// them.
	moved  bool
	record installation.Move
	// recorded is when record was last written.
	recorded time.Time
	// silent keeps the numbers of the first copy during the short ones after it.
	silent bool
	// progressErr is the first error of a look for a cancel or of a record of the
	// progress, which must not end the move.
	progressErr error
}

// finish records the result err of the move, and removes the new folders when the Core
// does not use them. It returns errCanceled alone when no copy is left of a move that a
// person canceled.
func (m *mover) finish(err error) error {
	switch {
	case err == nil:
		err = errors.Combine(m.enter(installation.MovePhaseDone), m.progressErr)
	case errors.Is(err, errCanceled):
		if err = m.remove(); err == nil {
			err = m.forget()
		}
		if err == nil {
			err = errCanceled
			break
		}
		err = m.fail(err)
	case errors.Is(err, errNothingSent):
		// The sender tells the person why, and a record would hide that.
		left := errors.Join(m.remove(), installation.RemoveMove(m.StateDir))
		if left != nil {
			err = m.fail(errors.Combine(err, left))
		}
	case m.moved:
		err = m.fail(err)
	default:
		err = m.fail(errors.Combine(err, m.remove()))
	}
	if left := xfs.RemoveFile(filepath.Join(m.StateDir, cancelFile)); left != nil {
		return errors.Join(err, left)
	}
	return err
}

// forget ends the record of a move that a person canceled. The record of older data
// stays, without an error, because it tells the person that the older Core is stopped.
func (m *mover) forget() error {
	if m.record.Older {
		return m.enter(installation.MovePhaseFailed)
	}
	return installation.RemoveMove(m.StateDir)
}

func (m *mover) fail(err error) error {
	m.record.Error = new(err.Error())
	return errors.Combine(err, m.enter(installation.MovePhaseFailed))
}

func (m *mover) remove() error {
	return errors.Join(lo.Map(m.made, func(dir string, _ int) error {
		return remove(dir)
	})...)
}

// checkCanceled returns errCanceled when a person canceled the move.
func (m *mover) checkCanceled() error {
	_, err := os.Lstat(filepath.Join(m.StateDir, cancelFile))
	if err == nil {
		return errCanceled
	}
	return errors.Skip(err, os.ErrNotExist)
}

// untilCanceled returns a context that ends with errCanceled once a person cancels the
// move. The caller must call stop, which ends the looks for that.
func (m *mover) untilCanceled(ctx context.Context) (_ context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	looks := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(progressInterval)
		defer ticker.Stop()
		var failed error
		for {
			if err := m.checkCanceled(); errors.Is(err, errCanceled) {
				cancel(err)
			} else if failed == nil {
				failed = err
			}
			select {
			case <-ctx.Done():
				looks <- failed
				return
			case <-ticker.C:
			}
		}
	}()
	return ctx, func() {
		cancel(nil)
		if err := <-looks; m.progressErr == nil {
			m.progressErr = err
		}
	}
}

// cancelOr returns errCanceled when that ended ctx, and err otherwise.
func cancelOr(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), errCanceled) {
		return errCanceled
	}
	return err
}

// enter records that the move is in phase.
func (m *mover) enter(phase installation.MovePhase) error {
	m.record.Phase = phase
	return m.write()
}

func (m *mover) write() error {
	m.recorded = time.Now()
	return installation.WriteMove(m.StateDir, m.record)
}

func (m *mover) progress(copied, total telem.Size) {
	if m.silent {
		return
	}
	m.record.Copied, m.record.Total = copied, total
	if time.Since(m.recorded) < progressInterval {
		return
	}
	if err := m.write(); m.progressErr == nil {
		m.progressErr = errors.Wrap(err, "failed to record the progress of the move")
	}
}

func (m *mover) run(ctx context.Context) (err error) {
	if err = m.enter(installation.MovePhaseCopying); err != nil {
		return err
	}
	c, err := openCopy(m.Config, storage.CopyConfig{
		From:       m.record.From,
		To:         m.record.To,
		OnProgress: m.progress,
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, c.Close()) }()
	if err = m.copy(ctx, c); err != nil {
		return err
	}
	return m.change(ctx, func(ctx context.Context) (io.Closer, error) {
		return c.Finish(ctx)
	})
}

// copy copies the data while the Core works on it, until only a small rest is left or
// the Core writes as fast as the copy. It returns errCanceled after a cancel.
func (m *mover) copy(ctx context.Context, c *storage.Copy) error {
	ctx, stop := m.untilCanceled(ctx)
	defer stop()
	rest, err := c.Update(ctx)
	m.silent = true
	defer func() { m.silent = false }()
	for err == nil && rest > smallRest {
		last := rest
		rest, err = c.Update(ctx)
		if rest > last/2 {
			break
		}
	}
	return cancelOr(ctx, err)
}

// change stops the Core, calls complete for the rest of the copy, and starts the Core
// with the new folder. When that fails, the Core uses the old folder again. Until the
// Core serves, what complete returns keeps each other start of it from the old folder.
func (m *mover) change(
	ctx context.Context,
	complete func(context.Context) (io.Closer, error),
) (err error) {
	if err = m.enter(installation.MovePhaseSwitching); err != nil {
		return err
	}
	// Cancel refuses from here on, so this look finds each one that it took before.
	if err = m.checkCanceled(); err != nil {
		return err
	}
	if err = m.Stop(); err != nil {
		// The Core can still stop later.
		return errors.Join(errors.Wrap(err, "the Core did not stop"), m.start(ctx))
	}
	held, err := complete(ctx)
	if err != nil {
		return errors.Combine(err, m.start(ctx))
	}
	release := sync.OnceValue(held.Close)
	defer func() { err = errors.Combine(err, release()) }()
	old, err := os.ReadFile(filepath.Clean(m.ConfigPath))
	if err != nil {
		return errors.Join(err, release(), m.start(ctx))
	}
	if err = m.use(ctx, old); err == nil {
		err = m.start(ctx)
	}
	if err == nil {
		return nil
	}
	if m.record.Older {
		err = errors.Wrap(err, "the Core cannot use the data of the older Core")
	} else {
		err = errors.Wrapf(err, "the Core cannot use the data in %s", m.record.To)
	}
	return errors.Join(err, m.Stop(), m.goBack(old), release(), m.start(ctx))
}

// goBack makes the Core use the old folder again. old is the content that its config
// file had.
func (m *mover) goBack(old []byte) (err error) {
	if m.undo != nil {
		defer func() { err = errors.Join(err, m.undo()) }()
	}
	if !m.moved {
		return nil
	}
	// A save that failed can have left the file as it was.
	now, err := os.ReadFile(filepath.Clean(m.ConfigPath))
	if err != nil || !bytes.Equal(now, old) {
		if err = m.Save(old); err != nil {
			return errors.Wrapf(
				err, "failed to put %s back in %s", m.record.From, m.ConfigPath,
			)
		}
	}
	m.moved = false
	return errors.Join(lo.Map(m.made, func(dir string, _ int) error {
		return mark(dir)
	})...)
}

// use makes the Core with the content old of its config file use the new folder.
func (m *mover) use(ctx context.Context, old []byte) error {
	data, err := m.edit(ctx, old)
	if err != nil {
		return err
	}
	// After a power cut, the marker must not be in a folder that the Core uses, because
	// a later move removes a folder that has it.
	for _, made := range m.made {
		if err = xfs.RemoveFile(filepath.Join(made, markerFile)); err != nil {
			return err
		}
		for _, dir := range []string{made, filepath.Dir(made)} {
			if err = xfs.Default.SyncDir(dir); err != nil {
				return err
			}
		}
	}
	// A save that fails can still have changed the file.
	m.moved = true
	return m.Save(data)
}

// start starts the Core, unless its start is off: an administrator can put a hold on it
// at any time.
func (m *mover) start(ctx context.Context) error {
	off, err := m.Off()
	if err != nil || off {
		return err
	}
	return m.Start(ctx)
}
