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
	replaceSuffix = ".tmp"
	heldAttempts  = 5
	heldInterval  = 20 * time.Millisecond
)

// ReplaceFile replaces the file at path with a new one that holds the content of r and
// has the permissions mode, also when the permission mask of the process is stricter. A
// reader gets the old file or the new one, never a part of one. The new file starts in
// the folder of path, so on Windows it takes the access of that folder. Two calls for
// one path must not overlap.
func ReplaceFile(path string, r io.Reader, mode os.FileMode) error {
	temp := path + replaceSuffix
	if err := RemoveFile(temp); err != nil {
		return err
	}
	err := writeNew(temp, r, mode)
	if err == nil {
		err = Replace(Default, temp, path)
	}
	if err == nil {
		return nil
	}
	return errors.Combine(err, errors.Skip(os.Remove(temp), os.ErrNotExist))
}

// Replace renames the file temp of fsys over the file name. Windows refuses that while
// another program has one of them open, so Replace then tries again for a moment.
func Replace(fsys FS, temp, name string) error {
	return retryHeld(func() error { return fsys.Rename(temp, name) })
}

// Remove removes the file or folder name from fsys, as FS.Remove does. Windows refuses
// that while another program has it open, so Remove then tries again for a moment.
func Remove(fsys FS, name string) error {
	return retryHeld(func() error { return fsys.Remove(name) })
}

// RemoveFile removes the file at path, and does nothing when there is none. Like
// Remove, it tries again for a moment while another program has the file open. It fails
// for a folder that is not empty.
func RemoveFile(path string) error {
	err := retryHeld(func() error { return os.Remove(path) })
	return errors.Skip(err, os.ErrNotExist)
}

// retryHeld calls op again for a moment while it fails because another program has the
// file open.
func retryHeld(op func() error) error {
	for range heldAttempts - 1 {
		if err := op(); !isHeld(err) {
			return err
		}
		time.Sleep(heldInterval)
	}
	return op()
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
