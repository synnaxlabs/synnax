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

	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"go.uber.org/zap"
)

// DisablePermissionBits does nothing on Windows.
func DisablePermissionBits() {}

// restrictServiceDirs lets only SYSTEM, the local Administrators group, and the account
// of the service open the config folder and the data folder of a Windows service, and
// each folder in them that is a link to another folder. It does nothing for a Core that
// no service runs. It logs a warning when it cannot restrict a folder, and when another
// account owns the config file, because the Core can still run.
func restrictServiceDirs(cfg CoreConfig) {
	if cfg.serviceConfigPath == "" {
		return
	}
	configDir := filepath.Dir(cfg.serviceConfigPath)
	dirs := []string{configDir}
	nested := []string{
		filepath.Join(configDir, "certs"),
		filepath.Join(configDir, "logs"),
	}
	if !*cfg.memBacked {
		dirs = append(dirs, cfg.dataPath)
		nested = append(nested, storage.Dirs(cfg.dataPath)...)
	}
	for _, dir := range nested {
		// The two folders cover a folder in them that is not a link. RestrictDir would
		// make a missing one, which storage uses to detect a disk that is not mounted.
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
		if restriction.Foreign != "" {
			cfg.L.Warn(
				"another account owns at least one file or folder in a folder of the "+
					"service, and can change the access to it: check all files in the "+
					"folder, then make the Administrators group their owner",
				path,
				zap.String("first", restriction.Foreign),
			)
		}
	}
	warnConfigOwner(cfg)
}

// warnConfigOwner logs a warning when an account other than SYSTEM, the local
// Administrators group, and the account of the service owns the config file.
func warnConfigOwner(cfg CoreConfig) {
	path := zap.String("path", cfg.serviceConfigPath)
	owner, err := xfs.OwnerSID(cfg.serviceConfigPath)
	if err != nil {
		cfg.L.Warn(
			"could not read the owner of the config file of the service",
			path,
			zap.Error(err),
		)
		return
	}
	trusted, err := xfs.TrustedSIDs()
	if err != nil {
		cfg.L.Warn("could not read the account of the service", zap.Error(err))
		return
	}
	if !slices.Contains(trusted, owner.String()) {
		cfg.L.Warn(
			"another account owns the config file of the service, and can change the "+
				"access to it: check the file, then make the Administrators group its "+
				"owner",
			path,
		)
	}
}
