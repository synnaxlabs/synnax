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
	"path/filepath"

	xfs "github.com/synnaxlabs/x/io/fs"
	"go.uber.org/zap"
)

// DisablePermissionBits does nothing on Windows.
func DisablePermissionBits() {}

// restrictServiceDirs lets only SYSTEM, the local Administrators group, the account of
// the service, and the owner of each folder open the config folder and the data folder
// of a Windows service. It does nothing for a Core that no service runs. It logs a
// warning when it cannot restrict a folder, because the Core can still run.
func restrictServiceDirs(cfg CoreConfig) {
	if cfg.serviceConfigPath == "" {
		return
	}
	dirs := []string{filepath.Dir(cfg.serviceConfigPath)}
	if !*cfg.memBacked {
		dirs = append(dirs, cfg.dataPath)
	}
	for _, dir := range dirs {
		path := zap.String("path", dir)
		changed, explicit, err := xfs.RestrictDir(dir)
		if err != nil {
			cfg.L.Warn(
				"could not restrict access to a folder of the service",
				path,
				zap.Error(err),
			)
			continue
		}
		if changed {
			cfg.L.Info("restricted access to a folder of the service", path)
		}
		if explicit {
			cfg.L.Warn(
				"the own access entries of a folder of the service give access to "+
					"other accounts",
				path,
			)
		}
	}
}
