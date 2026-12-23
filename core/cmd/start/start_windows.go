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

	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	"go.uber.org/zap"
)

// DisablePermissionBits does nothing on Windows.
func DisablePermissionBits() {}

// restrictServiceDirs lets only SYSTEM, the local Administrators group, the account of
// the service, and the owner of each folder open the config folder and the data folder
// of a Windows service, and each store that is a link to another folder. It does
// nothing for a Core that no service runs. It logs a warning when it cannot restrict a
// folder, and when a user that is not an administrator owns one, because the Core can
// still run.
func restrictServiceDirs(cfg CoreConfig) {
	if cfg.serviceConfigPath == "" {
		return
	}
	dirs := []string{filepath.Dir(cfg.serviceConfigPath)}
	if !*cfg.memBacked {
		dirs = append(dirs, cfg.dataPath)
		for _, store := range storage.StoreDirs(cfg.dataPath) {
			// The data folder covers a store that is not a link. RestrictDir would make
			// a missing one, which storage uses to detect a disk that is not mounted.
			if _, err := os.Readlink(store); err == nil {
				dirs = append(dirs, store)
			}
		}
	}
	for _, dir := range dirs {
		path := zap.String("path", dir)
		restriction, err := xfs.RestrictDir(dir)
		if err != nil {
			cfg.L.Warn(
				"could not restrict access to a folder of the service",
				path,
				zap.Error(err),
			)
			continue
		}
		if restriction.Changed {
			cfg.L.Info("restricted access to a folder of the service", path)
		}
		if restriction.Explicit {
			cfg.L.Warn(
				"the own access entries of a folder of the service give access to "+
					"other accounts",
				path,
			)
		}
		warnOwner(cfg, path, restriction.Owner)
	}
}

// warnOwner logs a warning when the account with the SID owner is not the account of
// the service, SYSTEM, or an administrator, and when it cannot tell.
func warnOwner(cfg CoreConfig, path zap.Field, owner string) {
	name, err := xfs.UntrustedAccount(owner)
	if err != nil {
		cfg.L.Warn(
			"could not check that an administrator owns a folder of the service",
			path,
			zap.String("owner", owner),
			zap.Error(err),
		)
		return
	}
	if name != "" {
		cfg.L.Warn(
			"a user that is not an administrator owns a folder of the service, and "+
				"keeps full access to it",
			path,
			zap.String("owner", name),
		)
	}
}
