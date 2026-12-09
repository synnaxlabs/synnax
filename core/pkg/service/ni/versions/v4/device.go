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
)

// typedKey returns the key that the device cutover gives the device with the legacy
// key, or nil for a blank legacy key.
func typedKey(key string) *device.Key {
	if key == "" {
		return nil
	}
	k := legacy.TypedKey(key)
	return &k
}

func migrateBaseAIChannelDevice(_ context.Context, key string) *device.Key {
	return typedKey(key)
}

func migrateBaseCIChannelDevice(_ context.Context, key string) *device.Key {
	return typedKey(key)
}

func migrateAITempBuiltinChannelDevice(_ context.Context, key string) *device.Key {
	return typedKey(key)
}
