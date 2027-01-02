// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start

import (
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// storageConfig holds the settings of the storage of a Core.
type storageConfig struct {
	dataPath             string
	memBacked            *bool
	updateBackupDisabled *bool
	readsChecked         *bool
	compressionDisabled  *bool
	diskReserve          *telem.Size
	backgroundDiskRate   *telem.Size
}

var _ config.Config[storageConfig] = storageConfig{}

func (c storageConfig) Validate() error {
	v := validate.New()
	v.NotEmptyString("data_path", c.dataPath)
	v.NotNil("mem_backed", c.memBacked)
	v.NotNil("update_backup_disabled", c.updateBackupDisabled)
	v.NotNil("reads_checked", c.readsChecked)
	v.NotNil("compression_disabled", c.compressionDisabled)
	v.Ternary(
		"disk_reserve",
		c.diskReserve != nil && *c.diskReserve < 0,
		"must not be negative",
	)
	v.Ternary(
		"background_disk_rate",
		c.backgroundDiskRate != nil && *c.backgroundDiskRate <= 0,
		"must be positive",
	)
	return v.Error()
}

func (c storageConfig) Override(other storageConfig) storageConfig {
	return storageConfig{
		dataPath:  override.String(c.dataPath, other.dataPath),
		memBacked: override.Nil(c.memBacked, other.memBacked),
		updateBackupDisabled: override.Nil(
			c.updateBackupDisabled,
			other.updateBackupDisabled,
		),
		readsChecked: override.Nil(c.readsChecked, other.readsChecked),
		compressionDisabled: override.Nil(
			c.compressionDisabled,
			other.compressionDisabled,
		),
		diskReserve: override.Nil(c.diskReserve, other.diskReserve),
		backgroundDiskRate: override.Nil(
			c.backgroundDiskRate,
			other.backgroundDiskRate,
		),
	}
}
