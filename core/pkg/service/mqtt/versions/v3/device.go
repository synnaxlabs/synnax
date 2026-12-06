// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	broker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker/versions/v0"
)

// typedKey returns the key that the device move gives the device with the legacy key,
// or nil for a blank legacy key.
func typedKey(key device.Key) *broker.Key {
	if key == "" {
		return nil
	}
	k := device.TypedKey(key)
	return &k
}

func migrateReadConfigDevice(_ context.Context, key device.Key) *broker.Key {
	return typedKey(key)
}

func migrateWriteConfigDevice(_ context.Context, key device.Key) *broker.Key {
	return typedKey(key)
}

func migrateEdgeConfigDevice(_ context.Context, key device.Key) *broker.Key {
	return typedKey(key)
}
