// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"context"

	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	device "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
)

// MigrateWriteConfig lifts a v3 write config to v4. It keys the device as the other
// device steps do.
func MigrateWriteConfig(ctx context.Context, old v3.WriteConfig) (WriteConfig, error) {
	cfg, err := autoMigrateWriteConfig(ctx, old)
	if err != nil {
		return WriteConfig{}, err
	}
	cfg.PersistConfig = old.PersistConfig
	cfg.Device = legacy.TypedKey(old.Device)
	return cfg, nil
}

// The device steps key each NI device by legacy.TypedKey of its legacy key, as the
// device cutover does. A key whose device is gone is dropped as a missing reference.

func migrateBaseAIChannelDevice(_ context.Context, key string) device.Key {
	return legacy.TypedKey(key)
}

func migrateBaseCIChannelDevice(_ context.Context, key string) device.Key {
	return legacy.TypedKey(key)
}

func migrateAITempBuiltinChannelDevice(_ context.Context, key string) device.Key {
	return legacy.TypedKey(key)
}

func migrateDigitalReadConfigDevice(_ context.Context, key string) device.Key {
	return legacy.TypedKey(key)
}
