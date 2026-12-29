// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin || windows

package fs

import (
	"os"
	"path/filepath"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// ClaimDir makes the folder at path, which only administrators can open when this
// process has their rights, and returns its path with no links in it. An empty folder
// at path gives its place to the new one. The folder above path must exist.
//
// ClaimDir changes nothing and returns validate.ErrValidation, with what a person can
// do, when path is not absolute, is a whole disk or a link, or holds something. It also
// does when another user of this computer could open the files or replace the folder:
// its disk is on another computer or keeps no access rights, or a user who is not an
// administrator can move a folder above it.
func ClaimDir(path string) (string, error) {
	path, err := claimDir(path)
	if err != nil {
		return "", ExplainDenied(err)
	}
	return path, nil
}

func claimDir(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", invalidf("%s is not the full path of a folder", path)
	}
	path = filepath.Clean(path)
	if isDiskRoot(path) {
		return "", invalidf("%s is a whole disk. Choose a folder on it", path)
	}
	if err := checkEmpty(path); err != nil {
		return "", err
	}
	above, err := resolve(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	if err = checkDisk(above); err != nil {
		return "", err
	}
	for dir := above; ; dir = filepath.Dir(dir) {
		if err = checkMovers(dir); err != nil {
			return "", err
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	path = filepath.Join(above, filepath.Base(path))
	// A user can have opened the old folder to others, so a new one takes its place.
	for _, old := range []string{filepath.Join(path, finderFile), path} {
		if err = os.Remove(old); errors.Skip(err, os.ErrNotExist) != nil {
			return "", err
		}
	}
	if err = mkdirClosed(path); err != nil {
		return "", err
	}
	return path, nil
}

// finderFile is the file that Finder puts in a folder that a person looks at.
const finderFile = ".DS_Store"

// checkEmpty returns an error unless an empty folder or nothing is at path.
func checkEmpty(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return invalidf("%s is not a folder", path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != finderFile {
			return invalidf("%s is not empty. Choose an empty folder", path)
		}
	}
	return nil
}

// moversError returns the error for a folder that a user who is not an administrator
// can move or replace.
func moversError(dir, fix string) error {
	return invalidf(
		"users who are not administrators can move or replace %s, and the files in it. %s",
		dir,
		fix,
	)
}

func invalidf(format string, args ...any) error {
	return errors.Mark(errors.Newf(format, args...), validate.ErrValidation)
}
