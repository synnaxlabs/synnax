// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"io"
	"os"
	"path/filepath"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// lockFile keeps two changes of the Core apart. It is in the folder of the service,
// beside the state folder.
const lockFile = "change.lock"

// Lock keeps every other change of the Core out until the caller closes the result: an
// update, an undo, a save of the settings, and a move of the data. dir is the state
// folder. Lock does not wait, and returns an error when another change works. A user
// who may not change the Core gets an error that matches os.ErrPermission.
func Lock(dir string) (io.Closer, error) {
	held, err := lock(filepath.Join(filepath.Dir(dir), lockFile))
	if err != nil && !errors.Is(err, os.ErrPermission) &&
		!errors.Is(err, os.ErrNotExist) {
		err = errors.Wrap(err, "another change of the Core is in progress")
	}
	return held, err
}

// lock locks the file at path. On Windows, no other process can even open a file that
// is locked.
func lock(path string) (io.Closer, error) {
	// Only the owner can open the file, because a user who can open it can lock it.
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err = errors.Combine(f.Close(), xfs.OwnByAdmins(path)); err != nil {
		return nil, err
	}
	return vfs.Default.Lock(path)
}
