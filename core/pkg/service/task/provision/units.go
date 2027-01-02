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
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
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
// slot decides before its port does, except for raw readings. A disabled input writes
// no samples, so it states no unit. A task has one writer, so two slots that share a
// channel in two units state none, and a disabled one follows those that are on.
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
		if slot.Disabled && !slot.Command {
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

// UnitTasksError is the validation error of a new unit for a channel that a task sets
// to another unit, or that tasks use without stating a unit that the new one converts
// to.
type UnitTasksError struct {
	// Sources holds the tasks whose scale or input sets the unit of the channel.
	Sources []resource.ID
	// Running holds the running tasks that write the channel. Each stores its samples
	// in the old unit until it starts again.
	Running []resource.ID
	// Outputs holds the tasks that send the values of the channel out of Synnax.
	Outputs []resource.ID
}

// Error implements error.
func (e UnitTasksError) Error() string { return e.Describe(resource.ID.String) }

// Unwrap returns validate.ErrValidation.
func (e UnitTasksError) Unwrap() error { return validate.ErrValidation }

// Describe returns the message of e with the name that name gives each task.
func (e UnitTasksError) Describe(name func(resource.ID) string) string {
	list := func(ids []resource.ID) string {
		return strings.Join(lo.Map(ids, func(id resource.ID, _ int) string {
			return name(id)
		}), ", ")
	}
	var parts []string
	if len(e.Sources) > 0 {
		parts = append(parts, "Change the unit in the scale or the input of each task "+
			"that sets it, then deploy the task: "+list(e.Sources)+".")
	}
	if len(e.Running) > 0 {
		parts = append(parts, "Stop each running task that writes the channel, "+
			"change the unit, and start it again: "+list(e.Running)+".")
	}
	if len(e.Outputs) > 0 {
		parts = append(parts, "Remove the channel from each task that sends it out, "+
			"since the task cannot use the new unit: "+list(e.Outputs)+".")
	}
	return strings.Join(parts, " ")
}

// unitUse is a use by a task of a channel whose unit changes.
type unitUse struct {
	task   task.Key
	change channel.Change
	// reads is true when the task sends the samples of the channel out, and false when
	// it writes them.
	reads bool
	// stated is the unit that the task states for the channel, or an empty string.
	stated  string
	running bool
}

// effect returns what the change does to the task of u, or an empty string for nothing.
// When the task refuses the change, effect also returns the list of refused that the
// task goes on, else nil. deploy is whether a deploy makes the change.
func (u unitUse) effect(deploy bool, refused *UnitTasksError) (string, *[]resource.ID) {
	prev, next := u.change.Prev, u.change.Next
	had, has := prev.UnitText(), next.UnitText()
	switch {
	case u.reads && u.stated == "" && u.change.Moves():
		return "sends the numbers as they are, so its channel must stay in " +
			cmp.Or(had, "no unit"), &refused.Outputs
	case u.reads && u.stated != "" && has != "" && !unit.Converts(has, u.stated):
		return fmt.Sprintf(
			"takes commands in %s, so its channel needs a unit that converts to %s",
			u.stated, u.stated,
		), &refused.Outputs
	case u.reads:
		before := describeCommands(had, u.stated)
		after := describeCommands(has, u.stated)
		if u.change.Moves() || before == after {
			return "", nil
		}
		return cmp.Or(after, before+" until this change"), nil
	// The task of a deploy states the unit too, and the last deploy decides.
	case u.stated != "" && u.stated != has && !deploy:
		return "sets the unit of its channel to " + u.stated + ", in its scale or input",
			&refused.Sources
	// The task stores its samples in the old unit until it starts again, which is right
	// only when the channel gets no unit.
	case u.stated == "" && u.running && !next.Virtual && next.Unit != prev.Unit &&
		has != "":
		return "writes its channel now, so it must stop before the unit changes",
			&refused.Running
	}
	return "", nil
}

// unitUses returns the uses by tasks of each channel whose unit changes, by task.
func (s *Service) unitUses(
	ctx context.Context,
	snap gorp.Snapshot,
	changes channel.Changes,
) ([][]unitUse, error) {
	changes = lo.Filter(changes, func(c channel.Change, _ int) bool {
		return c.Prev.Unit != c.Next.Unit || c.Prev.UnitText() != c.Next.UnitText()
	})
	held, err := s.cfg.Channel.Uses(ctx, snap, changes.Keys())
	if err != nil {
		return nil, err
	}
	var uses []unitUse
	holders := config.NewHolders()
	for i, c := range changes {
		for _, h := range held[i] {
			id, ok := holders.TaskOf(h.Holder)
			if !ok {
				continue
			}
			key, err := uuid.Parse(id.Key)
			if err != nil {
				return nil, err
			}
			uses = append(uses, unitUse{
				task: key, change: c, reads: h.Direction == channel.DirectionRead,
			})
		}
	}
	return lo.PartitionBy(uses, func(u unitUse) task.Key { return u.task }), nil
}

// checkUnits returns what changes do to the tasks that use their channels, and adds the
// tasks that refuse them to refused. deploy is whether deploys make the changes.
func (s *Service) checkUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	changes channel.Changes,
	deploy bool,
	refused *UnitTasksError,
) (affected []channel.AffectedProgram, err error) {
	tasks, err := s.unitUses(ctx, snap, changes)
	if err != nil || len(tasks) == 0 {
		return nil, err
	}
	running, err := task.Running(ctx, snap, s.cfg.Status, lo.Map(
		tasks, func(uses []unitUse, _ int) task.Key { return uses[0].task },
	))
	if err != nil {
		return nil, err
	}
	for _, uses := range tasks {
		t, slots, err := s.stated(ctx, snap, uses[0].task)
		if err != nil {
			return nil, err
		}
		if slices.Contains(s.cfg.AnyUnit, t.Type) {
			continue
		}
		var found []channel.ProgramChange
		for _, u := range uses {
			slot, _ := lo.Find(slots, func(s config.Slot) bool {
				return s.Channel == u.change.Next.Key()
			})
			u.stated, u.running = slot.Unit, slices.Contains(running, t.Key)
			message, by := u.effect(deploy, refused)
			if by != nil {
				*by = append(*by, t.ResourceID())
			}
			c := channel.ProgramChange{Message: message, Blocking: by != nil}
			if message != "" && !slices.Contains(found, c) {
				found = append(found, c)
			}
		}
		if len(found) > 0 {
			affected = append(affected, channel.AffectedProgram{
				Record: t.ResourceID(), Name: t.Name, Changes: found,
			})
		}
	}
	return affected, nil
}

// CheckUnit returns a UnitTasksError when a task refuses the unit that c gives its
// channel. deploy is whether the deploy of a task that states the unit makes c.
func (s *Service) CheckUnit(
	ctx context.Context,
	tx gorp.Tx,
	c channel.Change,
	deploy bool,
) error {
	var e UnitTasksError
	_, err := s.checkUnits(ctx, tx, channel.Changes{c}, deploy, &e)
	if err != nil || len(e.Sources)+len(e.Running)+len(e.Outputs) == 0 {
		return err
	}
	return e
}

// AffectedBy returns the tasks that send commands in other numbers after changes, and
// those that make the Core refuse them, as CheckUnit does. A task converts each command
// from the unit of its channel to the one that it states, so the first unit of the
// channel or a corrected one changes what it sends. A later unit that converts changes
// nothing. deploy is whether deploys make the changes.
func (s *Service) AffectedBy(
	ctx context.Context,
	snap gorp.Snapshot,
	changes channel.Changes,
	deploy bool,
) ([]channel.AffectedProgram, error) {
	return s.checkUnits(ctx, snap, changes, deploy, &UnitTasksError{})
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
				st.channel.Name,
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
