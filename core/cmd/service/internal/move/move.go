// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

// Package move moves the data of the Core service to another folder. The Core works on
// during the copy, which can take hours, and stops only for the last part of it. So the
// move has two halves: Request checks the new folder and records the move, and Run does
// it in a process of its own, which goes on after the person logs out.
//
// Receive changes the Core to a new folder in the same way, with the data of an older
// Core that comes in a stream.
package move

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Config describes the Core whose data moves.
type Config struct {
	// StateDir is the state folder, which holds the record of the move.
	//
	// [REQUIRED]
	StateDir string
	// ConfigPath is the path of the config file.
	//
	// [REQUIRED]
	ConfigPath string
	// Save replaces the config file with data.
	//
	// [REQUIRED]
	Save func(data []byte) error
	// Stop stops the service, and waits until the Core exits. It does nothing when the
	// service does not run.
	//
	// [REQUIRED]
	Stop func() error
	// Off reports whether the start of the service is off, such as by a hold.
	//
	// [REQUIRED]
	Off func() (bool, error)
	// Start starts the service, and waits until the Core serves.
	//
	// [REQUIRED]
	Start func(context.Context) error
}

// markerFile marks a new folder that the Core does not use yet. It tells such a folder
// from one that a person filled after a move that did not end.
const markerFile = "MOVING"

// cancelFile in the state folder asks the process of a move to give it up. A signal
// would not do: it could end the process while the Core is stopped.
const cancelFile = "move-cancel"

func mark(dir string) error {
	return os.WriteFile(filepath.Join(dir, markerFile), nil, xfs.UserRW)
}

// Request makes the folder at path to and records that a move of the data in from to it
// waits. It first removes what a move that did not end left behind.
//
// Request leaves no folder and returns validate.ErrValidation, with what a person can
// do, when the data cannot be in the folder: see fs.ClaimDir and storage.OpenCopy. The
// same holds for a folder in from.
func Request(cfg Config, from, to string) (err error) {
	lock, err := installation.Lock(cfg.StateDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	// Another request can wait for its process, which does not have the lock yet.
	if err = installation.CheckMove(cfg.StateDir); err != nil {
		return err
	}
	if err = discardLast(cfg, from); err != nil {
		return err
	}
	if err = checkOutside(from, to); err != nil {
		return err
	}
	if to, err = xfs.ClaimDir(to); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, remove(to))
		}
	}()
	if err = checkRoom(cfg, from, to); err != nil {
		return err
	}
	if err = mark(to); err != nil {
		return err
	}
	return record(cfg, installation.Move{From: from, To: to})
}

// record records that the move m waits.
func record(cfg Config, m installation.Move) error {
	// A cancel can come just after the end of the move that it means.
	if err := xfs.RemoveFile(filepath.Join(cfg.StateDir, cancelFile)); err != nil {
		return err
	}
	m.Phase = installation.MovePhaseWaiting
	return installation.WriteMove(cfg.StateDir, m)
}

func checkRoom(cfg Config, from, to string) error {
	c, err := openCopy(cfg, storage.CopyConfig{From: from, To: to})
	if err != nil {
		return err
	}
	return c.Close()
}

// openCopy opens a copy that leaves the free space that the Core keeps.
func openCopy(cfg Config, copyCfg storage.CopyConfig) (*storage.Copy, error) {
	settings, err := setting.Read(cfg.ConfigPath)
	if err != nil {
		return nil, err
	}
	copyCfg.DiskReserve = settings.DiskReserve
	return storage.OpenCopy(copyCfg)
}

// discardLast removes what a move that a crash or a power cut ended left behind, and
// its record. The Core keeps its data in the folder data.
func discardLast(cfg Config, data string) error {
	last, err := installation.ReadMove(cfg.StateDir)
	if err != nil || last == nil || last.Phase == installation.MovePhaseDone {
		return err
	}
	used, err := isSame(last.To, data)
	if err != nil || used {
		return err
	}
	if err = discard(last.To); err != nil {
		return err
	}
	if last.Older {
		if err = discardCertificates(cfg); err != nil {
			return err
		}
	}
	return installation.RemoveMove(cfg.StateDir)
}

// discard removes the folder dir when it has the marker.
func discard(dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, markerFile)); err != nil {
		return errors.Skip(err, os.ErrNotExist)
	}
	return remove(dir)
}

func remove(dir string) error {
	return errors.Wrapf(os.RemoveAll(dir), "failed to remove the copy in %s", dir)
}

// checkOutside returns an error when the folder to is the folder from or in it.
func checkOutside(from, to string) error {
	same, err := isSame(from, to)
	if err != nil {
		return err
	}
	if same {
		return validate.Errorf("the data is in %s already", to)
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(to))
	if err != nil {
		return err
	}
	for ; ; dir = filepath.Dir(dir) {
		if same, err = isSame(from, dir); err != nil {
			return err
		}
		if same {
			return validate.Errorf(
				"%s is in the folder of the data now. Choose another",
				to,
			)
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

// isSame reports whether a and b are the same folder. A folder that does not exist is
// not the same as another.
func isSame(a, b string) (bool, error) {
	infoA, err := os.Stat(a)
	if err != nil {
		return false, errors.Skip(err, os.ErrNotExist)
	}
	infoB, err := os.Stat(b)
	if err != nil {
		return false, errors.Skip(err, os.ErrNotExist)
	}
	return os.SameFile(infoA, infoB), nil
}

// waiting returns the move that waits for Run in the state folder dir. A move waits
// only as long as the process that called Request lives.
func waiting(dir string) (installation.Move, error) {
	m, err := installation.LiveMove(dir)
	if err != nil {
		return installation.Move{}, err
	}
	if m == nil || m.Phase != installation.MovePhaseWaiting {
		return installation.Move{}, errors.New("no move of the data waits")
	}
	return *m, nil
}

const (
	awaitInterval = 100 * time.Millisecond
	// awaitTimeout is how long the process of a move can take to begin.
	awaitTimeout = 30 * time.Second
)

// Await waits until another process does the move that Request recorded, but not until
// the move ends. When no process does in time, Await takes the request back and returns
// an error. It also returns the error of a move that failed at once.
func Await(ctx context.Context, cfg Config) error {
	ticker := time.NewTicker(awaitInterval)
	defer ticker.Stop()
	timeout := time.NewTimer(awaitTimeout)
	defer timeout.Stop()
	for {
		m, err := installation.ReadMove(cfg.StateDir)
		if err != nil {
			return err
		}
		if m == nil {
			return errNotStarted()
		}
		if m.Phase == installation.MovePhaseFailed {
			return errors.New(lo.FromPtr(m.Error))
		}
		if m.Phase != installation.MovePhaseWaiting {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Combine(ctx.Err(), Withdraw(cfg))
		case <-timeout.C:
			return errors.Combine(errNotStarted(), Withdraw(cfg))
		case <-ticker.C:
		}
	}
}

func errNotStarted() error { return errors.New("the move of the data did not start") }

// Withdraw takes back the request of a move that waits, and removes its folder. It
// leaves a move that a process does.
func Withdraw(cfg Config) (err error) {
	lock, err := installation.Lock(cfg.StateDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	m, err := installation.ReadMove(cfg.StateDir)
	if err != nil || m == nil || m.Phase != installation.MovePhaseWaiting {
		return err
	}
	if err = discard(m.To); err != nil {
		return err
	}
	return installation.RemoveMove(cfg.StateDir)
}

// ErrNotMoving is returned when no move of the data is in progress.
var ErrNotMoving = errors.Wrap(
	query.ErrNotFound,
	"no move of the data is in progress",
)

// Cancel makes the process of a move give it up, and returns once the copy is gone. The
// Core keeps its folder, and works on. Only a copy of older data leaves its record, and
// that has no error.
//
// Cancel returns ErrNotMoving when no move is in progress. It refuses a move that needs
// the Core stopped, because that one ends soon.
func Cancel(ctx context.Context, cfg Config) error {
	m, err := installation.LiveMove(cfg.StateDir)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrNotMoving
	}
	if m.Phase == installation.MovePhaseSwitching {
		return errors.Newf("too late to cancel: the Core changes to %s now", m.To)
	}
	if err = requestCancel(cfg.StateDir); err != nil {
		return err
	}
	return awaitCancel(ctx, cfg.StateDir)
}

// requestCancel puts the cancel file in the state folder dir. The file gets its owner
// before it is there, because on Windows each write of the record of the move removes
// the files of other accounts from dir.
func requestCancel(dir string) error {
	temp := filepath.Join(filepath.Dir(dir), cancelFile)
	if err := os.WriteFile(temp, nil, xfs.UserRW); err != nil {
		return err
	}
	if err := xfs.OwnByAdmins(temp); err != nil {
		return errors.Combine(err, os.Remove(temp))
	}
	return xfs.Replace(xfs.Default, temp, filepath.Join(dir, cancelFile))
}

func awaitCancel(ctx context.Context, dir string) error {
	ticker := time.NewTicker(awaitInterval)
	defer ticker.Stop()
	for {
		m, err := installation.ReadMove(dir)
		if err != nil || m == nil {
			return err
		}
		if m.Phase == installation.MovePhaseDone {
			return errors.Newf("too late to cancel: the data moved to %s", m.To)
		}
		if m.Phase == installation.MovePhaseFailed {
			if m.Error == nil {
				return nil
			}
			return errors.New(*m.Error)
		}
		if live, err := m.Live(); err != nil {
			return err
		} else if !live {
			return errors.New("the process that moved the data is gone")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
