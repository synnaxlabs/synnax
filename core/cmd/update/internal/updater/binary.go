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
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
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

// removeBinary removes the binary at path, if there is one.
func removeBinary(path string) error {
	return errors.Skip(os.Remove(path), os.ErrNotExist)
}

const (
	renameAttempts = 50
	renameInterval = 100 * time.Millisecond
)

// rename moves the binary at from to the path to. Windows refuses that while the
// process of a Core that stopped still ends, and while a virus scanner reads the
// binary, so there rename tries for some seconds.
func rename(from, to string) error {
	err := os.Rename(from, to)
	for range renameAttempts {
		if err == nil || runtime.GOOS != "windows" || errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(renameInterval)
		err = os.Rename(from, to)
	}
	return err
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

// oldVersion returns the version of the binary that an update replaced, or an empty
// string when there is none.
func oldVersion(ctx context.Context, inst installation.Installation) (string, error) {
	if _, err := os.Stat(inst.Old()); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return version.OfBinary(ctx, inst.Old())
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
