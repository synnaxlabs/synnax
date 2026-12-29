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
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// slotPrefix returns the prefix of the names of the channels that a deploy makes for
// the
// entry at i of a config, on the device with key.
func (s *Service[R, W, PR, PW]) slotPrefix(
	ctx context.Context,
	snap gorp.Snapshot,
	key *uuid.UUID,
) (func(i int) string, error) {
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
	return func(i int) string { return prefix + strconv.Itoa(i+1) }, nil
}

// readSlots returns the channel of each field that an entry of cfg reads. A new channel
// is named after the device and the position of the entry, such as port_2_pressure.
func (s *Service[R, W, PR, PW]) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
) ([]config.Slot, error) {
	prefix, err := s.slotPrefix(ctx, snap, s.readDevice(cfg))
	if err != nil {
		return nil, err
	}
	return s.reads.Slots(
		ctx, snap, lo.Map(s.entries(cfg), func(e ReadEntry, i int) read.SlotRead {
			return read.SlotRead{
				Read:     s.readOf(i, e),
				Keys:     []string{"entries", e.Key},
				Prefix:   prefix(i),
				Disabled: e.Disabled,
			}
		}),
	)
}

// writeSlots returns the command channel of each field that a target of cfg sends.
func (s *Service[R, W, PR, PW]) writeSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PW,
) ([]config.Slot, error) {
	prefix, err := s.slotPrefix(ctx, snap, s.writeDevice(cfg))
	if err != nil {
		return nil, err
	}
	return s.writes.Slots(
		ctx, snap, lo.Map(s.targets(cfg), func(t WriteTarget, i int) write.SlotWrite {
			return write.SlotWrite{
				Write:    s.writeOf(i, t),
				Keys:     []string{"targets", t.Key, "message"},
				Prefix:   prefix(i),
				Disabled: t.Disabled,
			}
		}),
	)
}
