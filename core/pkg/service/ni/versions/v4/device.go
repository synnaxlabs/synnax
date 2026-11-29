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

	device "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
)

// MigrateWriteConfig lifts a v3 write config to v4. The v4 config holds its own device
// field, which the stored migrations set.
func MigrateWriteConfig(ctx context.Context, old v3.WriteConfig) (WriteConfig, error) {
	cfg, err := autoMigrateWriteConfig(ctx, old)
	cfg.PersistConfig = old.PersistConfig
	return cfg, err
}

func migrateBaseAIChannelDevice(context.Context, string) device.Key {
	return device.Key{}
}

func migrateBaseCIChannelDevice(context.Context, string) device.Key {
	return device.Key{}
}

func migrateAITempBuiltinChannelDevice(context.Context, string) device.Key {
	return device.Key{}
}

func migrateDigitalReadConfigDevice(context.Context, string) device.Key {
	return device.Key{}
}
