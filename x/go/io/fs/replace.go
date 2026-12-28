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
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/synnaxlabs/x/errors"
)

const (
	replaceSuffix   = ".tmp"
	replaceAttempts = 5
	replaceInterval = 20 * time.Millisecond
)

// ReplaceFile replaces the file at path with a new one that holds the content of r and
// has the permissions mode, also when the permission mask of the process is stricter. A
// reader gets the old file or the new one, never a part of one. The new file starts in
// the folder of path, so on Windows it takes the access of that folder. Two calls for
// one path must not overlap.
func ReplaceFile(path string, r io.Reader, mode os.FileMode) error {
	temp := path + replaceSuffix
	if err := os.Remove(temp); errors.Skip(err, os.ErrNotExist) != nil {
		return err
	}
	err := writeNew(temp, r, mode)
	if err == nil {
		err = replace(os.Rename, temp, path)
	}
	if err == nil {
		return nil
	}
	return errors.Combine(err, errors.Skip(os.Remove(temp), os.ErrNotExist))
}

// replace moves the file temp over the file path with rename. Windows refuses that
// while another program has one of them open, so replace then tries again for a moment.
func replace(rename func(from, to string) error, temp, path string) error {
	for range replaceAttempts - 1 {
		if err := rename(temp, path); !isHeld(err) {
			return err
		}
		time.Sleep(replaceInterval)
	}
	return rename(temp, path)
}

func writeNew(path string, r io.Reader, mode os.FileMode) (err error) {
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	if _, err = io.Copy(f, r); err != nil {
		return err
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	return f.Sync()
}
