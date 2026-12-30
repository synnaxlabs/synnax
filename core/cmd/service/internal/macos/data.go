// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package macos

import (
	"io/fs"
	"path/filepath"

	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/unix"
)

// CopyData gives the service a copy of from, the data folder of a Core that a person
// starts by hand, and returns the folder of the copy. It does not change the old
// folder. No Core can work on the data, and from must be a full path on the disk of the
// service.
func (h Host) CopyData(from string) (string, error) {
	if !filepath.IsAbs(from) {
		return "", errors.Wrapf(
			validate.ErrValidation,
			"write the full path of the data folder in the config file, such as "+
				"\"data: /Users/name/synnax-data\". %q is not a full path", from,
		)
	}
	if err := makeDir(h.Dir()); err != nil {
		return "", err
	}
	to := filepath.Join(h.Dir(), "data")
	err := storage.Clone(from, to)
	switch {
	case errors.Is(err, storage.ErrLocked):
		return "", errors.Mark(errors.Newf(
			"another Core uses the data in %s. Stop it, then try again", from,
		), storage.ErrLocked)
	case errors.Is(err, fs.ErrNotExist):
		err = errors.Wrap(err, "the folder holds no data of a Core, so correct its "+
			"path in the config file")
	case errors.Is(err, fs.ErrExist):
		err = errors.Wrapf(err, "move %s to another folder", to)
	case errors.Is(err, unix.EXDEV):
		err = errors.Wrap(err, "copy the folder to the disk of macOS, and correct "+
			"its path in the config file")
	case errors.Is(err, fs.ErrPermission):
		err = errors.Wrap(err, "move the folder out of Desktop, Documents, and "+
			"Downloads, and correct its path in the config file")
	}
	if err != nil {
		return "", errors.Wrapf(err, "failed to copy the data in %s", from)
	}
	return to, nil
}
