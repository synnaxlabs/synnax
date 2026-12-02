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

	slave "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave/versions/v0"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
)

// typedKey returns the key that the device cutover gives the slave with the legacy
// key, or nil for a blank legacy key.
func typedKey(key string) *slave.Key {
	if key == "" {
		return nil
	}
	k := legacy.TypedKey(key)
	return &k
}

func migrateBaseReadChannelDevice(_ context.Context, key string) *slave.Key {
	return typedKey(key)
}

func migrateBaseWriteChannelDevice(_ context.Context, key string) *slave.Key {
	return typedKey(key)
}

func migrateSlaveStartupParametersDevice(_ context.Context, key string) *slave.Key {
	return typedKey(key)
}
