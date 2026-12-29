// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package start

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"go.uber.org/zap"
)

// DisablePermissionBits does nothing on Windows.
func DisablePermissionBits() {}

// RestrictConfigDir lets only SYSTEM, the local Administrators group, and the account
// of the service open the folder of the config file at path, and the folders of the
// certificates and the logs in it when they are links to other folders. It logs a
// warning when it cannot restrict a folder, and when another account owns the config
// file, because the Core can still run.
func RestrictConfigDir(ins alamos.Instrumentation, path string) {
	dir := filepath.Dir(path)
	restrictDirs(ins, dir, filepath.Join(dir, "certs"), filepath.Join(dir, "logs"))
	warnConfigOwner(ins, path)
}

// restrictDataDir does the same as RestrictConfigDir for the data folder of a Windows
// service. It does nothing for a Core that no service runs.
func restrictDataDir(cfg CoreConfig) {
	if cfg.serviceConfigPath == "" || *cfg.memBacked {
		return
	}
	restrictDirs(cfg.Instrumentation, cfg.dataPath, storage.Dirs(cfg.dataPath)...)
}

// restartProcess does nothing, because Windows cannot replace the program of a process.
func restartProcess(string, string) error { return nil }

// restrictDirs restricts the folder at path, and each folder of nested in it that is a
// link to another folder.
func restrictDirs(ins alamos.Instrumentation, path string, nested ...string) {
	dirs := []string{path}
	for _, dir := range nested {
		// The folder at path covers a folder in it that is not a link. RestrictDir
		// would make a missing one, which storage uses to detect a disk that is not
		// mounted.
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) || (err == nil && info.IsDir()) {
			continue
		}
		dirs = append(dirs, dir)
	}
	for _, dir := range dirs {
		path := zap.String("path", dir)
		restriction, err := xfs.RestrictDir(dir)
		if err != nil {
			ins.L.Warn(
				"could not restrict access to a folder of the service",
				path,
				zap.Error(err),
			)
			continue
		}
		if restriction.Changed {
			ins.L.Info("restricted access to a folder of the service", path)
		}
		if restriction.Explicit {
			ins.L.Warn(
				"the own access entries of a folder of the service give access to "+
					"other accounts",
				path,
			)
		}
		if restriction.Foreign != "" {
			ins.L.Warn(
				"another account owns at least one file or folder in a folder of the "+
					"service, and can change the access to it: check all files in the "+
					"folder, then make the Administrators group their owner",
				path,
				zap.String("first", restriction.Foreign),
			)
		}
	}
}

// warnConfigOwner logs a warning when an account other than SYSTEM, the local
// Administrators group, and the account of the service owns the config file.
func warnConfigOwner(ins alamos.Instrumentation, config string) {
	path := zap.String("path", config)
	owner, err := xfs.OwnerSID(config)
	if err != nil {
		ins.L.Warn(
			"could not read the owner of the config file of the service",
			path,
			zap.Error(err),
		)
		return
	}
	trusted, err := xfs.TrustedSIDs()
	if err != nil {
		ins.L.Warn("could not read the account of the service", zap.Error(err))
		return
	}
	if !slices.Contains(trusted, owner.String()) {
		ins.L.Warn(
			"another account owns the config file of the service, and can change the "+
				"access to it: check the file, then make the Administrators group its "+
				"owner",
			path,
		)
	}
}
