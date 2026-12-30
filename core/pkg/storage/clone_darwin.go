// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/unix"
)

// Clone makes the folder to, which must not exist, a copy of the data directory from.
// The copy belongs to the user of this process. It takes no space until one of the two
// changes, so both must be on the same disk: if not, the error matches unix.EXDEV.
//
// Clone returns an error that matches ErrLocked while a Core works on the data, and
// validate.ErrValidation when from holds a link or a special file. After an error, it
// leaves no copy.
func Clone(from, to string) (err error) {
	if from, err = filepath.EvalSymlinks(from); err != nil {
		return err
	}
	lock, err := acquireLock(from, vfs.Default)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	if err = os.Mkdir(to, 0o700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, os.RemoveAll(to))
		}
	}()
	return filepath.WalkDir(from, func(path string, e fs.DirEntry, err error) error {
		if err != nil || path == from {
			return err
		}
		name, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		copied := filepath.Join(to, name)
		if e.IsDir() {
			return os.Mkdir(copied, 0o700)
		}
		if !e.Type().IsRegular() {
			return validate.Errorf(
				"%s is a link or a special file, which a copy of the data cannot hold",
				path,
			)
		}
		return errors.Wrapf(
			unix.Clonefile(path, copied, unix.CLONE_NOFOLLOW|unix.CLONE_NOOWNERCOPY),
			"failed to copy %s", path,
		)
	})
}
