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
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
)

const binaryMode = 0o755

// writeBinary writes the binary that r gives to path, which anyone can run.
func writeBinary(path string, r io.Reader) error {
	out, err := os.OpenFile(
		filepath.Clean(path),
		os.O_CREATE|os.O_WRONLY|os.O_TRUNC,
		binaryMode,
	)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, r); err == nil {
		// A rename can outlive a power loss that drops the content.
		err = out.Sync()
	}
	if err = errors.Combine(err, out.Close()); err != nil {
		return err
	}
	// The umask can remove permission bits from the mode of a new file.
	return os.Chmod(path, binaryMode)
}

const (
	heldAttempts = 50
	heldInterval = 100 * time.Millisecond
)

// retryHeld calls op, which moves or removes a binary, until it succeeds. Windows
// refuses that while the process of the binary still ends, and while a virus scanner
// reads the binary, so there retryHeld tries for up to 5 seconds.
func retryHeld(op func() error) error {
	err := op()
	for range heldAttempts {
		if err == nil || runtime.GOOS != "windows" || errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(heldInterval)
		err = op()
	}
	return err
}

// rename moves the binary at from to the path to.
func rename(from, to string) error {
	return retryHeld(func() error { return os.Rename(from, to) })
}

// remove removes the binary at path, and does nothing when there is none.
func remove(path string) error {
	err := retryHeld(func() error { return os.Remove(path) })
	return errors.Skip(err, os.ErrNotExist)
}

// replace moves the binary of inst to inst.Old, then moves the binary at staged in its
// place.
func replace(inst installation.Installation, staged string) error {
	if err := rename(inst.Binary, inst.Old()); err != nil {
		return err
	}
	if err := rename(staged, inst.Binary); err != nil {
		return errors.Combine(err, rename(inst.Old(), inst.Binary))
	}
	return nil
}

// swapOld swaps the binary of inst with the one that an update replaced. swapped is
// whether that one is in place, which is also true when only the last move failed.
func swapOld(inst installation.Installation) (swapped bool, err error) {
	swap := inst.Binary + ".swap"
	if err = rename(inst.Binary, swap); err != nil {
		return false, err
	}
	if err = rename(inst.Old(), inst.Binary); err != nil {
		return false, errors.Combine(err, rename(swap, inst.Binary))
	}
	return true, rename(swap, inst.Old())
}
