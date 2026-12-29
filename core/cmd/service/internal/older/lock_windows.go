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
	"io/fs"
	"os"
	"path/filepath"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// readLock returns the state of the lock file at path. A Core keeps the file open and
// lets no other program open it.
func readLock(path string) (lock, error) {
	f, err := os.Open(filepath.Clean(path))
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return lock{held: true}, nil
	}
	if err != nil {
		return lock{}, errors.Skip(err, fs.ErrNotExist)
	}
	return lock{}, f.Close()
}
