// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// stateUnits sets the Unit of each of slots to the unit that the task gives the samples
// of its channel, or to an empty string when the task does not know it. The scale of a
// slot decides before its port does, except for raw readings. A disabled slot writes no
// samples, so it states no unit. A task has one writer, so two slots that share a
// channel in two units state none.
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
		if slot.Disabled {
			slot.Unit = ""
			continue
		}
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
		if slot.Channel == 0 {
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

// stated returns the task with key and its slots, each with the unit that the task
// states. A config that cannot deploy yet has none.
func (s *Service) stated(
	ctx context.Context,
	snap gorp.Snapshot,
	key task.Key,
) (task.Task, []config.Slot, error) {
	t, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return task.Task{}, nil, err
	}
	slots, err := s.slots(ctx, snap, t)
	return t, slots, errors.Skip(err, validate.ErrValidation)
}

// StatedUnit returns the unit that the task with key gives the samples of the channel
// with key ch, or an empty string when its config does not say.
func (s *Service) StatedUnit(
	ctx context.Context,
	snap gorp.Snapshot,
	key task.Key,
	ch channel.Key,
) (string, error) {
	_, slots, err := s.stated(ctx, snap, key)
	held, _ := lo.Find(slots, func(s config.Slot) bool { return s.Channel == ch })
	return held.Unit, err
}

// TakesUnit reports whether an output that states a unit, or an empty string, takes the
// commands of its channel after the unit of the channel becomes text. Commands with no
// unit are numbers that it sends as they are. moved reports whether the commands leave
// a unit, so that their numbers change. The Core refuses a unit that an output does not
// take.
func TakesUnit(stated, text string, moved bool) bool {
	if stated == "" {
		return !moved
	}
	return text == "" || unit.Converts(text, stated)
}

// AffectedBy returns the tasks that send commands in other numbers after changes, and
// those that make the Core refuse them. A task converts each command from the unit of
// its channel to the one that it states, so the first unit of the channel or a
// corrected one changes what it sends. A later unit that converts changes nothing.
func (s *Service) AffectedBy(
	ctx context.Context,
	snap gorp.Snapshot,
	changes channel.Changes,
) ([]channel.AffectedProgram, error) {
	changes = lo.Filter(changes, func(c channel.Change, _ int) bool {
		return c.Moves() || c.Prev.UnitText() != c.Next.UnitText()
	})
	uses, err := s.cfg.Channel.Uses(ctx, snap, changes.Keys())
	if err != nil {
		return nil, err
	}
	holders := config.NewHolders()
	outputs := lo.FilterMap(lo.Flatten(uses), func(u channel.Use, _ int) (
		resource.ID, bool,
	) {
		id, ok := holders.TaskOf(u.Holder)
		return id, ok && u.Direction == channel.DirectionRead
	})
	var affected []channel.AffectedProgram
	for _, id := range lo.Uniq(outputs) {
		key, err := uuid.Parse(id.Key)
		if err != nil {
			return nil, err
		}
		t, slots, err := s.stated(ctx, snap, key)
		if err != nil {
			return nil, err
		}
		var found []channel.ProgramChange
		for _, slot := range slots {
			c, ok := changes.Of(slot.Channel)
			if !ok || !slot.Command {
				continue
			}
			if !TakesUnit(slot.Unit, c.Next.UnitText(), c.Moves()) {
				found = append(found, channel.ProgramChange{
					Message:  describeRefusal(c.Prev.UnitText(), slot.Unit),
					Blocking: true,
				})
				continue
			}
			before := describeCommands(c.Prev.UnitText(), slot.Unit)
			message := describeCommands(c.Next.UnitText(), slot.Unit)
			if c.Moves() || message == before {
				continue
			}
			if message == "" {
				message = before + " until this change"
			}
			found = append(found, channel.ProgramChange{Message: message})
		}
		if len(found) > 0 {
			affected = append(affected, channel.AffectedProgram{
				Record: id, Name: t.Name, Changes: lo.Uniq(found),
			})
		}
	}
	return affected, nil
}

// describeRefusal returns why an output that states a unit, or an empty string, does
// not take the commands of a channel that leaves the unit has.
func describeRefusal(has, stated string) string {
	if stated == "" {
		return "sends the numbers as they are, so its channel must stay in " + has
	}
	return fmt.Sprintf(
		"takes commands in %s, so its channel needs a unit that converts to %s",
		stated, stated,
	)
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
// none. takeUnit refuses the deploy when the task cannot convert them. A channel that
// the deploy creates has no older samples, so its unit is at channel.UnlabeledUnit.
func (p planner) takeUnit(st *step) {
	next, held := st.slot.Unit, st.channel.UnitText()
	if next == "" || next == held || !unit.Measures(st.channel.DataType) {
		return
	}
	refuse := func(err error) {
		if st.err == nil {
			st.err = slotError(err, st.slot)
		}
	}
	if st.slot.Command && held != "" {
		if !unit.Converts(held, next) {
			refuse(validate.Errorf(
				"channel %s is in %s, but %s takes %s. Pick a channel in a unit that "+
					"converts to %s, or add a scale, then deploy the task.",
				st.channel.Handle,
				held,
				st.slot.Entry,
				next,
				next,
			))
		}
		return
	}
	acts := []channel.Action{
		channel.NewSetUnitAction(channel.SetUnitPayload{Unit: next}),
	}
	if st.change == changeCreate {
		acts = []channel.Action{channel.NewLabelUnitAction(channel.LabelUnitPayload{
			Key: channel.UnlabeledUnit, Unit: next,
		})}
	} else if p.correctUnits && held != "" {
		acts = relabel(st.channel, next)
	}
	ch, err := channel.Reduce(st.channel, acts...)
	if err != nil {
		refuse(err)
		return
	}
	st.channel, st.edits = ch, append(st.edits, acts...)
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
