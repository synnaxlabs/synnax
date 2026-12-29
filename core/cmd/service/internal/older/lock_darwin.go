// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package older

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/unix"
)

// readLock returns the state of the lock file at path.
func readLock(path string) (_ lock, err error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return lock{}, errors.Skip(err, fs.ErrNotExist)
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	// F_GETLK takes no lock. It tells which process has one that stops this one.
	spec := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart}
	if err = unix.FcntlFlock(f.Fd(), unix.F_GETLK, &spec); err != nil {
		return lock{}, err
	}
	if spec.Type == unix.F_UNLCK {
		return lock{}, nil
	}
	return lock{held: true, process: new(uint32(spec.Pid))}, nil
}
