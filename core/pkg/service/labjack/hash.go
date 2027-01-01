// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/content"
)

// hashedTables returns the tables of the records that a hash of hashReferences reads.
func hashedTables() []string {
	return append(device.HashedTables(), scale.HashedTables()...)
}

// hashReferences returns the config.ServiceConfig.HashReferences of a config of type C.
// It hashes the device that deviceOf returns, and then the scales of the uses that
// usesOf returns.
func (s *Service) hashReferences[C any](
	deviceOf func(*C) *device.Key,
	usesOf func(*C) []scale.Use,
) func(context.Context, gorp.Snapshot, *C, *content.Hash) error {
	hashScales := s.scales.HashReferences(usesOf)
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		c *C,
		h *content.Hash,
	) error {
		if key := deviceOf(c); key != nil {
			if err := s.Devices.Hash(ctx, snap, h, *key); err != nil {
				return err
			}
		}
		return hashScales(ctx, snap, c, h)
	}
}
