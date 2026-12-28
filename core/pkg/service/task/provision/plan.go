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
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// change is what a deploy does to the channel of a slot.
type change uint8

const (
	changeNone change = iota
	changeCreate
	changeType
)

// step is a slot and its channel as the deploy leaves it.
type step struct {
	slot    config.Slot
	channel channel.Channel
	change  change
}

var floatTypes = []telem.DataType{telem.Float32T, telem.Float64T}

// Plan returns the slots of t, each with the name of the channel that the next Apply
// makes for it as snap sees it, or no name when the slot keeps what it has.
func (s *Service) Plan(
	ctx context.Context,
	snap gorp.Snapshot,
	t task.Task,
) ([]task.ChannelSlot, error) {
	steps, err := s.plan(ctx, snap, t)
	if err != nil {
		return nil, err
	}
	return lo.Map(steps, func(st step, _ int) task.ChannelSlot {
		out := task.ChannelSlot{
			Path:      slices.Concat([]string{"config"}, st.slot.Path),
			DataTypes: st.slot.Accepts,
		}
		if st.change == changeCreate {
			out.Name = st.channel.Name
		}
		return out
	}), nil
}

// plan returns what a deploy of t does to each of its slots. It writes nothing.
func (s *Service) plan(
	ctx context.Context,
	snap gorp.Snapshot,
	t task.Task,
) ([]step, error) {
	store, ok := s.cfg.Configs.Store(t.Type)
	if !ok {
		return nil, errors.Wrapf(validate.ErrValidation, "unknown task type %q", t.Type)
	}
	slots, err := store.Slots(ctx, snap, t.Key)
	if err != nil {
		return nil, err
	}
	if err = checkShared(slots); err != nil {
		return nil, err
	}
	stored, err := s.channels(ctx, snap, slots)
	if err != nil {
		return nil, err
	}
	p := planner{svc: s, task: t, stored: stored, promised: make(set.Set[string])}
	steps := make([]step, 0, len(slots))
	for _, slot := range slots {
		st := step{slot: slot}
		if slot.RawOf {
			if len(steps) == 0 || !rawSlot(&st, steps[len(steps)-1].channel) {
				continue
			}
		}
		if err = p.settle(ctx, snap, &st, steps); err != nil {
			return nil, err
		}
		steps = append(steps, st)
	}
	return steps, nil
}

// channels returns the stored channels that slots hold, by key.
func (s *Service) channels(
	ctx context.Context,
	snap gorp.Snapshot,
	slots []config.Slot,
) (map[channel.Key]channel.Channel, error) {
	keys := lo.Uniq(lo.FilterMap(slots, func(s config.Slot, _ int) (channel.Key, bool) {
		return s.Channel, s.Channel != 0
	}))
	if len(keys) == 0 {
		return nil, nil
	}
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.KeyBy(channels, func(ch channel.Channel) channel.Key {
		return ch.Key()
	}), nil
}

// checkShared returns a path error on both slots when two enabled slots that are
// Exclusive hold one channel.
func checkShared(slots []config.Slot) error {
	first := make(map[channel.Key]config.Slot, len(slots))
	for _, s := range slots {
		if s.Channel == 0 || s.Disabled || !s.Exclusive {
			continue
		}
		other, ok := first[s.Channel]
		if !ok {
			first[s.Channel] = s
			continue
		}
		err := errors.Wrap(
			validate.ErrValidation, "two enabled entries use this channel",
		)
		return errors.Combine(slotError(err, other), slotError(err, s))
	}
	return nil
}

// planner decides the channel of each slot of a task, in order.
type planner struct {
	svc  *Service
	task task.Task
	// stored holds the channels that the slots hold.
	stored map[channel.Key]channel.Channel
	// promised holds the names that earlier slots take.
	promised set.Set[string]
}

// settle sets the channel and the change of st. earlier holds the steps before it.
func (p planner) settle(
	ctx context.Context,
	snap gorp.Snapshot,
	st *step,
	earlier []step,
) error {
	ch, ok := p.stored[st.slot.Channel]
	if ok && (st.slot.Disabled || ch.Virtual == st.slot.Virtual) {
		st.channel = ch
		if !st.slot.Disabled && !slices.Contains(st.slot.Accepts, ch.DataType) {
			st.channel.DataType, st.change = st.slot.DataType, changeType
		}
		return nil
	}
	if st.slot.Disabled {
		return nil
	}
	st.change = changeCreate
	st.channel = channel.Channel{
		Name:     st.slot.Name,
		DataType: st.slot.DataType,
		Virtual:  st.slot.Virtual,
	}
	if st.slot.RawOf {
		input := earlier[len(earlier)-1].channel
		st.channel.Group, st.channel.Project = input.Group, input.Project
	} else if err := p.place(ctx, snap, &st.channel); err != nil {
		return err
	}
	name, err := p.svc.cfg.Channel.FreeName(
		ctx,
		snap,
		st.channel.Project,
		channel.Place{
			Group: st.channel.Group,
			Name:  st.channel.Name,
		},
		p.promised,
	)
	if err != nil {
		return err
	}
	st.channel.Name = name
	p.promised.Add(name)
	return nil
}

// place puts ch in the channel folder of the task and in the project of that folder. It
// returns a path error on the folder when the folder is of another project.
func (p planner) place(
	ctx context.Context,
	snap gorp.Snapshot,
	ch *channel.Channel,
) error {
	folder := p.task.ChannelGroup
	if folder == nil {
		return nil
	}
	owner, err := project.GroupProject(ctx, snap, folder, resource.TypeChannel)
	if err != nil {
		return validate.PathedError(err, "channel_group")
	}
	if owner != nil && !sameProject(owner, p.task.Project) {
		return validate.PathedError(errors.Wrap(
			validate.ErrValidation, "the folder belongs to another project",
		), "channel_group")
	}
	ch.Group, ch.Project = lo.ToPtr(group.Key(*folder)), owner
	return nil
}

// rawSlot fills the slot of st, which saves the raw readings of input, from input. It
// returns false when input holds no numbers, or is not made yet and st is disabled.
func rawSlot(st *step, input channel.Channel) bool {
	if !telem.Reducible(input.DataType) || input.DataType == telem.TimestampT ||
		input.DataType == telem.BooleanT {
		return false
	}
	st.slot.Name = strings.TrimSuffix(input.Name, "_scaled") + "_raw"
	st.slot.Virtual = input.Virtual
	st.slot.Accepts = floatTypes
	// Volts need the fraction that an integer drops.
	st.slot.DataType = telem.Float64T
	if slices.Contains(floatTypes, input.DataType) {
		st.slot.DataType = input.DataType
	}
	return true
}
