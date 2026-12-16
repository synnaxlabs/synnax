// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package secret

import (
	"os"
	"path/filepath"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// createTemp creates a new file in dir whose name starts with prefix. Only its owner
// can read it.
func createTemp(dir, prefix string) (*os.File, error) {
	return os.CreateTemp(dir, prefix+"*.tmp")
}

func mkdirPrivate(path string) error { return os.Mkdir(path, xfs.UserRWX) }

func restrictToOwner(alamos.Instrumentation, string) {}

func syncDir(path string) error {
	d, err := os.Open(filepath.Clean(path))
	if err != nil {
		return err
	}
	return errors.Combine(d.Sync(), d.Close())
}
