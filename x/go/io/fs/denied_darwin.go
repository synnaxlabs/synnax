// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs

import (
	"os"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/unix"
)

// ExplainDenied returns err with the setting of macOS that a person must change, when
// the privacy settings kept this program from a file, whatever rights it has. It
// returns every other error unchanged.
func ExplainDenied(err error) error {
	denied, ok := errors.AsType[*os.PathError](err)
	// A file that only its access rights close gives EACCES.
	if !ok || !errors.Is(denied.Err, unix.EPERM) {
		return err
	}
	program, programErr := os.Executable()
	if programErr != nil {
		return errors.Combine(err, programErr)
	}
	return errors.Wrapf(
		err,
		"macOS does not let the program %s open %s. In System Settings, open Privacy & "+
			"Security, choose Full Disk Access, and add the program",
		program,
		denied.Path,
	)
}
