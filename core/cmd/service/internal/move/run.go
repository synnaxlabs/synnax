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
	"os"
	"path/filepath"
	"sync"
	"time"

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
	record, err := waiting(cfg.StateDir)
	if err != nil {
		return err
	}
	m := &mover{Config: cfg, record: record}
	defer func() { err = errors.Combine(err, xfs.RemoveFile(m.cancelPath())) }()
	if err = m.run(ctx); err == nil {
		return errors.Combine(m.enter(installation.MovePhaseDone), m.progressErr)
	}
	if errors.Is(err, errCanceled) {
		if err = remove(record.To); err == nil {
			return installation.RemoveMove(cfg.StateDir)
		}
	} else if !m.moved {
		err = errors.Combine(err, remove(record.To))
	}
	m.record.Error = new(err.Error())
	return errors.Combine(err, m.enter(installation.MovePhaseFailed))
}

var errCanceled = errors.New("the move was canceled")

type mover struct {
	Config
	// cancel ends the copy.
	cancel context.CancelCauseFunc
	// moved is whether the config file can name the new folder, so nothing may remove
	// it.
	moved bool
	// mu guards the fields below, because the copy calls progress from several
	// goroutines.
	mu     sync.Mutex
	record installation.Move
	// recorded is when record was last written.
	recorded time.Time
	// checked is when the mover last looked for a cancel.
	checked time.Time
	// silent keeps the numbers of the first copy during the short ones after it.
	silent bool
	// progressErr is the first error of a look for a cancel or of a record of the
	// progress, which must not end the move.
	progressErr error
}

func (m *mover) cancelPath() string { return filepath.Join(m.StateDir, cancelFile) }

// checkCanceled returns errCanceled when a person canceled the move.
func (m *mover) checkCanceled() error {
	_, err := os.Lstat(m.cancelPath())
	if err == nil {
		return errCanceled
	}
	return errors.Skip(err, os.ErrNotExist)
}

// enter records that the move is in phase.
func (m *mover) enter(phase installation.MovePhase) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record.Phase = phase
	return m.write()
}

func (m *mover) write() error {
	m.recorded = time.Now()
	return installation.WriteMove(m.StateDir, m.record)
}

func (m *mover) progress(copied, total telem.Size) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lookForCancel()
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

func (m *mover) lookForCancel() {
	if m.record.Phase != installation.MovePhaseCopying ||
		time.Since(m.checked) < progressInterval {
		return
	}
	m.checked = time.Now()
	if err := m.checkCanceled(); errors.Is(err, errCanceled) {
		m.cancel(err)
	} else if m.progressErr == nil {
		m.progressErr = err
	}
}

func (m *mover) setSilent(silent bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.silent = silent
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
	return m.change(ctx, c)
}

// copy copies the data while the Core works on it, until only a small rest is left or
// the Core writes as fast as the copy. It returns errCanceled after a cancel.
func (m *mover) copy(ctx context.Context, c *storage.Copy) error {
	ctx, m.cancel = context.WithCancelCause(ctx)
	defer m.cancel(nil)
	rest, err := c.Update(ctx)
	m.setSilent(true)
	defer m.setSilent(false)
	for err == nil && rest > smallRest {
		last := rest
		rest, err = c.Update(ctx)
		if rest > last/2 {
			break
		}
	}
	if cause := context.Cause(ctx); errors.Is(cause, errCanceled) {
		return cause
	}
	return err
}

// change completes the copy of a stopped Core, and starts the Core with it. When that
// fails, the Core uses the old folder again.
func (m *mover) change(ctx context.Context, c *storage.Copy) (err error) {
	// Until the Core serves, no other start of it can write to the old folder.
	held, err := c.Finish(ctx)
	if err != nil {
		return errors.Combine(err, m.start(ctx))
	}
	release := sync.OnceValue(held.Close)
	defer func() { err = errors.Combine(err, release()) }()
	old, err := os.ReadFile(filepath.Clean(m.ConfigPath))
	if err != nil {
		return errors.Join(err, release(), m.start(ctx))
	}
	if err = m.use(old); err == nil {
		err = m.start(ctx)
	}
	if err == nil {
		return nil
	}
	err = errors.Wrapf(err, "the Core cannot use the data in %s", m.record.To)
	return errors.Join(err, m.Stop(), m.goBack(old), release(), m.start(ctx))
}

// goBack makes the Core use the old folder again. old is the content that its config
// file had.
func (m *mover) goBack(old []byte) error {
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
	return mark(m.record.To)
}

// use makes the Core with the content old of its config file use the new folder.
func (m *mover) use(old []byte) error {
	data, err := setting.WithData(old, m.record.To)
	if err != nil {
		return err
	}
	// After a power cut, the marker must not be in a folder that the Core uses, because
	// a later move removes a folder that has it.
	if err = xfs.RemoveFile(filepath.Join(m.record.To, markerFile)); err != nil {
		return err
	}
	for _, dir := range []string{m.record.To, filepath.Dir(m.record.To)} {
		if err = xfs.Default.SyncDir(dir); err != nil {
			return err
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
