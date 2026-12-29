// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.
package bus

import (
	"context"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// readSlots returns the channel of each field that an entry of cfg reads. A new channel
// is named after the device and the position of the entry, such as port_2_pressure.
func (s *Service[R, W, PR, PW]) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
) ([]config.Slot, error) {
	key := s.readDevice(cfg)
	if key == nil {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a device"), "device",
		)
	}
	name, err := s.deviceName(ctx, snap, *key)
	if err != nil {
		return nil, err
	}
	prefix := channel.EscapeName(name) + "_"
	return s.reads.Slots(
		ctx, snap, lo.Map(s.entries(cfg), func(e ReadEntry, i int) read.SlotRead {
			return read.SlotRead{
				Read:     s.readOf(i, e),
				Keys:     []string{"entries", e.Key},
				Prefix:   prefix + strconv.Itoa(i+1),
				Disabled: e.Disabled,
			}
		}),
	)
}
