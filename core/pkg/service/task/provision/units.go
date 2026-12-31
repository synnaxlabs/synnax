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
	"fmt"
	"maps"
	"slices"
	"uuid"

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

// AffectedBy returns the tasks that send commands in other numbers after changes, or
// skip them. A task converts each command from the unit of its channel to the one that
// it states, so the first unit of the channel or a corrected one changes what it sends.
// A later unit changes nothing, since the commands convert.
func (s *Service) AffectedBy(
	ctx context.Context,
	snap gorp.Snapshot,
	changes channel.Changes,
) ([]channel.AffectedProgram, error) {
	uses, err := s.cfg.Channel.Uses(ctx, snap, changes.Keys())
	if err != nil {
		return nil, err
	}
	var (
		holders  = config.NewHolders()
		affected []channel.AffectedProgram
	)
	for i, c := range changes {
		if c.Moves() || c.Prev.UnitText() == c.Next.UnitText() {
			continue
		}
		for _, use := range uses[i] {
			id, ok := holders.TaskOf(use.Holder)
			if !ok || use.Direction != channel.DirectionRead {
				continue
			}
			key, err := uuid.Parse(id.Key)
			if err != nil {
				return nil, err
			}
			t, err := s.retrieve(ctx, snap, key)
			if err != nil {
				return nil, err
			}
			stated, err := s.StatedUnit(ctx, snap, key, c.Next.Key())
			if err != nil {
				return nil, err
			}
			message := describeCommands(c.Next.UnitText(), stated)
			if before := describeCommands(
				c.Prev.UnitText(),
				stated,
			); message == before {
				continue
			} else if message == "" {
				message = before + " until this change"
			}
			affected = append(affected, channel.AffectedProgram{
				Record:  id,
				Name:    t.Name,
				Changes: []channel.ProgramChange{{Message: message}},
			})
		}
	}
	return affected, nil
}

// describeCommands returns what a task that states a unit does with commands in has, or
// an empty string when it sends their numbers as they are.
func describeCommands(has, stated string) string {
	switch {
	case has == "" || stated == "" || has == stated:
		return ""
	case !unit.Converts(has, stated):
		return fmt.Sprintf(
			"skips each command, since %s does not convert to %s", has, stated,
		)
	case unit.Differ(has, stated):
		return fmt.Sprintf("converts each command from %s to %s", has, stated)
	default:
		return ""
	}
}

// takeUnit gives the channel of st the unit that its slot states. The task converts
// commands from the unit of their channel, so a command changes only a channel that has
// none. It returns a path error when the task cannot convert them.
func (p planner) takeUnit(st *step) error {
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
	acts := []channel.Action{
		channel.NewSetUnitAction(channel.SetUnitPayload{Unit: next}),
	}
	if p.correctUnits && held != "" {
		acts = relabel(st.channel, next)
	}
	ch, err := channel.Reduce(st.channel, acts...)
	if err != nil {
		return slotError(err, st.slot)
	}
	st.channel, st.unitEdits = ch, acts
	return nil
}

// relabel returns the actions that call the unit of ch text, for its stored samples
// too.
func relabel(ch channel.Channel, text string) []channel.Action {
	var acts []channel.Action
	for _, key := range slices.Sorted(maps.Keys(ch.Units)) {
		if ch.Units[key] == ch.UnitText() {
			acts = append(acts, channel.NewLabelUnitAction(
				channel.LabelUnitPayload{Key: key, Unit: text},
			))
		}
	}
	return acts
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
	return append(acts, st.unitEdits...)
}
