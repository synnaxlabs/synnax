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

// replace moves the binary of inst to inst.Old, then moves the binary at staged in its
// place.
func replace(inst installation.Installation, staged string) error {
	if err := installation.MoveBinary(inst.Binary, inst.Old()); err != nil {
		return err
	}
	if err := installation.MoveBinary(staged, inst.Binary); err != nil {
		return errors.Combine(err, installation.MoveBinary(inst.Old(), inst.Binary))
	}
	return nil
}

// swapOld swaps the binary of inst with the one that an update replaced. swapped is
// whether that one is in place, which is also true when only the last move failed.
func swapOld(inst installation.Installation) (swapped bool, err error) {
	swap := inst.Binary + ".swap"
	if err = installation.MoveBinary(inst.Binary, swap); err != nil {
		return false, err
	}
	if err = installation.MoveBinary(inst.Old(), inst.Binary); err != nil {
		return false, errors.Combine(err, installation.MoveBinary(swap, inst.Binary))
	}
	return true, installation.MoveBinary(swap, inst.Old())
}
