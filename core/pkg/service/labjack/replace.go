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
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
)

// Replace gives the device stored under key the hardware of the device stored under
// replacement, then deletes the replacement. When the models differ, it first fits the
// tasks of the device to the other one: mover.Refit applies fit to the two devices.
// Replace fails as move.Writer.Refit and device.Writer.Replace do.
func (s *Service) Replace(
	ctx context.Context,
	tx gorp.Tx,
	mover move.Writer,
	key, replacement device.Key,
	fit move.Refit,
) (move.Refitted, error) {
	var devices []device.Device
	if err := s.Devices.NewRetrieve().
		Where(device.MatchKeys(key, replacement)).
		Entries(&devices).
		Exec(ctx, tx); err != nil {
		return move.Refitted{}, err
	}
	var res move.Refitted
	if len(devices) == 2 && devices[0].Model != devices[1].Model {
		fit.Device = device.ResourceID(key)
		fit.Replacement = device.ResourceID(replacement)
		var err error
		if res, err = mover.Refit(ctx, fit); err != nil {
			return move.Refitted{}, err
		}
	}
	if err := s.Devices.NewWriter(tx).Replace(ctx, key, replacement); err != nil {
		return move.Refitted{}, err
	}
	return res, nil
}
