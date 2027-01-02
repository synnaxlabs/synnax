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
// no
// samples, so it states no unit. A task has one writer, so two slots that share a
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

// refusal is why a task refuses another unit of a channel.
type refusal uint8

const (
	// refusalNone is for a task that takes the unit.
	refusalNone refusal = iota
	// refusalSource is for a task that writes the channel and states another unit.
	refusalSource
	// refusalRunning is for a running task that writes the channel and states no unit.
	refusalRunning
	// refusalOutput is for a task that sends out commands that it would get wrong.
	refusalOutput
)

// unitUse is how a task uses a channel whose unit changes.
type unitUse struct {
	task   task.Task
	change channel.Change
	// reads is true when the task sends the samples of the channel out, and false when
	// it writes them.
	reads bool
	// stated is the unit that the task states for the channel, or an empty string.
	stated  string
	refusal refusal
}

// unitUses returns each use by a task of a channel whose unit changes. deploy is
// whether a deploy makes the changes.
func (s *Service) unitUses(
	ctx context.Context,
	snap gorp.Snapshot,
	changes channel.Changes,
	deploy bool,
) ([]unitUse, error) {
	changes = lo.Filter(changes, func(c channel.Change, _ int) bool {
		return c.Prev.Unit != c.Next.Unit || c.Prev.UnitText() != c.Next.UnitText()
	})
	holders, err := s.cfg.Channel.Uses(ctx, snap, changes.Keys())
	if err != nil {
		return nil, err
	}
	type stating struct {
		task  task.Task
		slots []config.Slot
	}
	var (
		uses    []unitUse
		loaded  = make(map[resource.ID]stating)
		configs = config.NewHolders()
	)
	for i, c := range changes {
		for _, h := range holders[i] {
			id, ok := configs.TaskOf(h.Holder)
			if !ok {
				continue
			}
			t, ok := loaded[id]
			if !ok {
				key, err := uuid.Parse(id.Key)
				if err != nil {
					return nil, err
				}
				if t.task, t.slots, err = s.stated(ctx, snap, key); err != nil {
					return nil, err
				}
				loaded[id] = t
			}
			if slices.Contains(s.cfg.AnyUnit, t.task.Type) {
				continue
			}
			held, _ := lo.Find(t.slots, func(s config.Slot) bool {
				return s.Channel == c.Next.Key()
			})
			use := unitUse{
				task: t.task, change: c, stated: held.Unit,
				reads: h.Direction == channel.DirectionRead,
			}
			if use.refusal, err = s.refusalOf(ctx, snap, use, deploy); err != nil {
				return nil, err
			}
			uses = append(uses, use)
		}
	}
	return uses, nil
}

// refusalOf returns why the task of u refuses the change of its channel.
func (s *Service) refusalOf(
	ctx context.Context,
	snap gorp.Snapshot,
	u unitUse,
	deploy bool,
) (refusal, error) {
	next := u.change.Next
	text := next.UnitText()
	switch {
	case u.reads && u.stated == "":
		// The task sends the numbers as they are, and a first unit changes none.
		if u.change.Moves() {
			return refusalOutput, nil
		}
	case u.reads:
		// The task would skip every later command.
		if text != "" && !unit.Converts(text, u.stated) {
			return refusalOutput, nil
		}
	case u.stated != "":
		// The task of a deploy states the unit too, and the last deploy decides.
		if text != u.stated && !deploy {
			return refusalSource, nil
		}
	case !next.Virtual && next.Unit != u.change.Prev.Unit && text != "":
		// The task stores its samples in the old unit until it starts again. No unit
		// is fine, since that converts no sample.
		running, err := task.Running(ctx, snap, s.cfg.Status, []task.Key{u.task.Key})
		if len(running) > 0 {
			return refusalRunning, err
		}
		return refusalNone, err
	}
	return refusalNone, nil
}

// CheckUnit returns a UnitTasksError when a task refuses the unit that c gives its
// channel. deploy is whether the deploy of a task that states the unit makes c.
func (s *Service) CheckUnit(
	ctx context.Context,
	tx gorp.Tx,
	c channel.Change,
	deploy bool,
) error {
	uses, err := s.unitUses(ctx, tx, channel.Changes{c}, deploy)
	if err != nil {
		return err
	}
	refused := make(map[refusal][]resource.ID)
	for _, u := range uses {
		if u.refusal != refusalNone {
			refused[u.refusal] = append(refused[u.refusal], u.task.ResourceID())
		}
	}
	if len(refused) == 0 {
		return nil
	}
	return UnitTasksError{
		Sources: refused[refusalSource],
		Running: refused[refusalRunning],
		Outputs: refused[refusalOutput],
	}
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
	uses, err := s.unitUses(ctx, snap, changes, deploy)
	if err != nil {
		return nil, err
	}
	var affected []channel.AffectedProgram
	for _, u := range uses {
		c := channel.ProgramChange{
			Message: u.describe(), Blocking: u.refusal != refusalNone,
		}
		if c.Message == "" {
			continue
		}
		id := u.task.ResourceID()
		i := slices.IndexFunc(affected, func(p channel.AffectedProgram) bool {
			return p.Record == id
		})
		if i < 0 {
			i = len(affected)
			affected = append(affected, channel.AffectedProgram{
				Record: id, Name: u.task.Name,
			})
		}
		if !slices.Contains(affected[i].Changes, c) {
			affected[i].Changes = append(affected[i].Changes, c)
		}
	}
	return affected, nil
}

// describe returns what the change does to the task of u, or an empty string when it
// changes no number.
func (u unitUse) describe() string {
	prev, next := u.change.Prev.UnitText(), u.change.Next.UnitText()
	switch {
	case u.refusal == refusalSource:
		return "sets the unit of its channel to " + u.stated + ", in its scale or input"
	case u.refusal == refusalRunning:
		return "writes its channel now, so it must stop before the unit changes"
	case u.refusal == refusalOutput && u.stated == "":
		return "sends the numbers as they are, so its channel must stay in " +
			cmp.Or(prev, "no unit")
	case u.refusal == refusalOutput:
		return fmt.Sprintf(
			"takes commands in %s, so its channel needs a unit that converts to %s",
			u.stated, u.stated,
		)
	}
	before, after := describeCommands(prev, u.stated), describeCommands(next, u.stated)
	switch {
	case !u.reads || u.change.Moves() || before == after:
		return ""
	case after == "":
		return before + " until this change"
	default:
		return after
	}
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
