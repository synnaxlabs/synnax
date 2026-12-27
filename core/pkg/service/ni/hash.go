// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/x/content"
)

// hashDevices returns the config.ServiceConfig.HashReferences of a config of type C. It
// hashes the device of each enabled channel of the config. channelsOf returns the
// channels of a config, and deviceOf the device of a channel and whether the channel is
// disabled.
func hashDevices[C, Ch any](
	devices *device.Service,
	channelsOf func(*C) []Ch,
	deviceOf func(Ch) (key *device.Key, disabled bool),
) func(context.Context, gorp.Snapshot, *C, *content.Hash) error {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		c *C,
		h *content.Hash,
	) error {
		channels := channelsOf(c)
		keys := make([]device.Key, 0, len(channels))
		for _, ch := range channels {
			if key, disabled := deviceOf(ch); !disabled && key != nil {
				keys = append(keys, *key)
			}
		}
		return devices.Hash(ctx, snap, h, keys...)
	}
}
