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
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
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
	if _, ok := errors.AsType[validate.PathError](err); ok {
		err = validate.PathedError(err, "config")
	}
	if err != nil {
		return nil, err
	}
	stored, err := s.channels(ctx, snap, slots)
	if err != nil {
		return nil, err
	}
	p := planner{
		svc:  s,
		task: t,
		folderProject: sync.OnceValues(func() (*project.Key, error) {
			return task.ChannelProject(ctx, snap, t)
		}),
		stored:   stored,
		promised: make(set.Set[string]),
	}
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

// checkKeys returns a path error on both entries when an entry that needs a new channel
// has the key of another entry, since a set action reaches only the first of them.
func checkKeys(steps []step) error {
	joined := func(path []string) string { return strings.Join(path, "\x00") }
	creates := make(set.Set[string])
	for _, st := range steps {
		if st.change != changeCreate {
			continue
		}
		for i := range st.slot.Path {
			creates.Add(joined(st.slot.Path[:i+1]))
		}
	}
	first := make(map[string]step, len(creates))
	for _, st := range steps {
		s := st.slot
		for i := range s.Path {
			entry := joined(s.Path[:i+1])
			if !creates.Contains(entry) {
				continue
			}
			other, ok := first[entry]
			if !ok {
				first[entry] = st
				continue
			}
			if slices.Equal(other.slot.Position[:i+1], s.Position[:i+1]) {
				continue
			}
			err := errors.Wrapf(
				validate.ErrValidation,
				"%s and %s have the same key, so neither can get a new channel. Remove "+
					"both, add them again with the channels they had, then deploy the task",
				entryName(other),
				entryName(st),
			)
			return errors.Join(slotError(err, other.slot), slotError(err, s))
		}
	}
	return nil
}

// entryName returns what an error calls the entry of st: its port and its channel.
func entryName(st step) string {
	name := st.channel.Name
	if name == "" {
		name = st.slot.Name
	}
	if name == "" {
		return st.slot.Entry
	}
	return st.slot.Entry + " (" + name + ")"
}

// checkShared returns a path error on both slots when two enabled slots of steps that
// are Exclusive keep one channel in the same field.
func checkShared(steps []step) error {
	type use struct {
		channel channel.Key
		field   string
	}
	first := make(map[use]config.Slot, len(steps))
	for _, st := range steps {
		s := st.slot
		if st.change == changeCreate || s.Channel == 0 || s.Disabled || !s.Exclusive {
			continue
		}
		u := use{channel: s.Channel, field: s.Path[len(s.Path)-1]}
		other, ok := first[u]
		if !ok {
			first[u] = s
			continue
		}
		err := errors.Wrapf(
			validate.ErrValidation,
			"%s and %s both use channel %s. Give each its own channel, or switch one "+
				"off, then deploy the task",
			other.Entry,
			s.Entry,
			st.channel.Name,
		)
		return errors.Join(slotError(err, other), slotError(err, s))
	}
	return nil
}

// fits reports whether the slot of st takes its channel as it is.
func fits(st step) bool {
	return st.slot.Misfit == config.MisfitKeep ||
		slices.Contains(st.slot.Accepts, st.channel.DataType) ||
		st.slot.Converts && st.channel.Virtual && bothNumbers(st)
}

// bothNumbers reports whether the slot of st and its channel both hold numbers.
func bothNumbers(st step) bool {
	return config.IsNumber(st.channel.DataType) && config.IsNumber(st.slot.DataType)
}

// checkTypes returns a path error on each enabled slot of steps that keeps a channel
// that the slot does not take.
func checkTypes(steps []step) error {
	var errs []error
	for _, st := range steps {
		if st.slot.Disabled || fits(st) {
			continue
		}
		errs = append(errs, slotError(errors.Wrapf(
			validate.ErrValidation,
			"channel %s holds %s, but %s needs %s. Pick another channel or New channel, "+
				"then deploy the task",
			st.channel.Name,
			st.channel.DataType,
			st.slot.Entry,
			st.slot.DataType,
		), st.slot))
	}
	return errors.Join(errs...)
}

// planner decides the channel of each slot of a task, in order.
type planner struct {
	svc  *Service
	task task.Task
	// folderProject returns the project of the channel folder of task, or an error when
	// a new channel cannot go into the folder.
	folderProject func() (*project.Key, error)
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
	if ch, ok := p.stored[st.slot.Channel]; ok {
		st.channel = ch
		changes := st.slot.Misfit == config.MisfitChange && !st.slot.Disabled
		if changes && !fits(*st) && bothNumbers(*st) {
			st.channel.DataType, st.change = st.slot.DataType, changeType
			// A later slot of the same channel starts from the new type.
			p.stored[st.slot.Channel] = st.channel
		}
		return nil
	}
	if st.slot.Disabled {
		return nil
	}
	if st.slot.Unnamed != nil {
		return validate.PathedError(st.slot.Unnamed, "config")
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
	} else {
		folderProject, err := p.folderProject()
		if err != nil {
			return err
		}
		st.channel.Group, st.channel.Project = p.task.ChannelGroup, folderProject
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

// rawSlot fills the slot of st, which saves the raw readings of input, from input. It
// returns false when input holds no numbers, or is not made yet and st is disabled.
func rawSlot(st *step, input channel.Channel) bool {
	if !config.IsNumber(input.DataType) {
		return false
	}
	st.slot.Name = strings.TrimSuffix(input.Name, "_scaled") + "_raw"
	st.slot.Virtual = input.Virtual
	st.slot.Accepts = config.FloatTypes()
	// Volts need the fraction that an integer drops.
	st.slot.DataType = telem.Float64T
	if slices.Contains(st.slot.Accepts, input.DataType) {
		st.slot.DataType = input.DataType
	} else {
		st.slot.Accepts = append(st.slot.Accepts, input.DataType)
	}
	return true
}
