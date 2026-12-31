// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package provision

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// stateUnits sets the Unit of each of slots to the unit that the task gives the samples
// of its channel, or to an empty string when the task does not know it. The scale of a
// slot decides before its port does, except for raw readings. A task has one writer, so
// two slots that share a channel in two units state none.
func (s *Service) stateUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	slots []config.Slot,
) error {
	scales, err := s.cfg.Scale.ByKey(ctx, snap, lo.FilterMap(
		slots,
		func(s config.Slot, _ int) (scale.Key, bool) {
			return lo.FromPtr(s.Scale), s.Scale != nil
		},
	))
	if err != nil {
		return err
	}
	shared := make(map[channel.Key]string, len(slots))
	for i := range slots {
		slot := &slots[i]
		if slot.Scale != nil {
			sc := scales[*slot.Scale]
			if !slot.RawOf {
				slot.Unit = sc.ScaledUnit
			} else if slot.Unit == "" {
				slot.Unit = sc.RawUnit
			}
		}
		// An ICD of an earlier version can hold a text that no channel takes.
		text, err := channel.ParseUnit(slot.Unit)
		if err != nil {
			text = ""
		}
		slot.Unit = text
		if slot.Channel == 0 || slot.Disabled {
			continue
		}
		if other, ok := shared[slot.Channel]; ok && other != slot.Unit {
			slot.Unit = ""
		}
		shared[slot.Channel] = slot.Unit
	}
	for i := range slots {
		if u, ok := shared[slots[i].Channel]; ok {
			slots[i].Unit = u
		}
	}
	return nil
}

// StatedUnit returns the unit that the task with key gives the samples of the channel
// with key ch, or an empty string when its config does not say.
func (s *Service) StatedUnit(
	ctx context.Context,
	snap gorp.Snapshot,
	key task.Key,
	ch channel.Key,
) (string, error) {
	t, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return "", err
	}
	slots, err := s.slots(ctx, snap, t)
	// A config that cannot deploy yet states nothing.
	if err = errors.Skip(err, validate.ErrValidation); err != nil {
		return "", err
	}
	held, _ := lo.Find(slots, func(s config.Slot) bool { return s.Channel == ch })
	return held.Unit, nil
}

// takeUnit gives the channel of st the unit that its slot states. The task converts
// commands from the unit of their channel, so a command changes only a channel that has
// none. It returns a path error when the task cannot convert them.
func takeUnit(st *step) error {
	next, held := st.slot.Unit, st.channel.UnitText()
	if next == "" || next == held || !unit.Measures(st.channel.DataType) {
		return nil
	}
	if st.slot.Command && held != "" {
		if unit.Converts(held, next) {
			return nil
		}
		return slotError(validate.Errorf(
			"channel %s is in %s, but %s takes %s. Pick a channel in a unit that converts "+
				"to %s, or add a scale, then deploy the task.",
			st.channel.Name,
			held,
			st.slot.Entry,
			next,
			next,
		), st.slot)
	}
	ch, err := channel.Reduce(
		st.channel, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: next}),
	)
	if err != nil {
		return slotError(err, st.slot)
	}
	st.channel = ch
	return nil
}

// edits returns the actions that change the channel of st from what it was to what the
// deploy makes of it.
func edits(st step) []channel.Action {
	var acts []channel.Action
	if st.channel.DataType != st.prev.DataType {
		acts = append(acts, channel.NewSetAction(channel.SetPayload{
			Path: []string{"data_type"}, Value: st.channel.DataType,
		}))
	}
	if u := st.channel.UnitText(); u != st.prev.UnitText() {
		acts = append(acts, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: u}))
	}
	return acts
}
