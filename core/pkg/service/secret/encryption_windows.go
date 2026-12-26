// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package secret

import (
	"crypto/rand"
	"os"
	"path/filepath"

	"github.com/synnaxlabs/alamos"
	xfs "github.com/synnaxlabs/x/io/fs"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"
)

// syncDir does nothing, because Windows cannot flush a directory opened for reading.
func syncDir(string) error { return nil }

// createTemp creates a new file in dir whose name starts with prefix. From the moment
// the file exists, only SYSTEM, the local Administrators group, and the user of this
// process can open it.
func createTemp(dir, prefix string) (*os.File, error) {
	sids, err := xfs.TrustedSIDs()
	if err != nil {
		return nil, err
	}
	sa, err := xfs.SecurityAttributes(sids, "")
	if err != nil {
		return nil, err
	}
	name := filepath.Join(dir, prefix+rand.Text()+".tmp")
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_WRITE,
		0,
		sa,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "createtemp", Path: name, Err: err}
	}
	return os.NewFile(uintptr(h), name), nil
}

// restrictToOwner removes access to the file at path that other accounts get from its
// folder. Other accounts are all except its owner, the user of this process, SYSTEM,
// and the local Administrators group. It logs when it changes the access. It logs a
// warning when it cannot, and when the file's own entries give access to other
// accounts, because an operator set those entries and the Core can still run.
func restrictToOwner(ins alamos.Instrumentation, path string) {
	restriction, err := xfs.RestrictFile(path)
	if err != nil {
		ins.L.Warn(
			"could not restrict access to the secrets key file to its owner",
			zap.String("path", path),
			zap.Error(err),
		)
		return
	}
	if restriction.Changed {
		ins.L.Info(
			"restricted access to the secrets key file to its owner",
			zap.String("path", path),
		)
	}
	if restriction.Explicit {
		ins.L.Warn(
			"the secrets key file's own access entries give access to other accounts",
			zap.String("path", path),
		)
	}
}
