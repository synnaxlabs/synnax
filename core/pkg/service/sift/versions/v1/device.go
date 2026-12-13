// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	environment "github.com/synnaxlabs/synnax/pkg/service/sift/environment/versions/v0"
)

// migrateStreamConfigDevice returns the key that the device move gives the Sift device
// with key, or nil for a blank key.
func migrateStreamConfigDevice(
	_ context.Context,
	key device.Key,
) *environment.Key {
	if key == "" {
		return nil
	}
	k := device.TypedKey(key)
	return &k
}
