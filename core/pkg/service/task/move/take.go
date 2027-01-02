// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package move

import (
	"context"
	"fmt"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Take is what one task loses when another that writes the same channels takes them.
type Take struct {
	// Task is the task that takes the channels.
	Task task.Key `json:"task" msgpack:"task"`
	// From is the task that loses its entries for them.
	From task.Key `json:"from" msgpack:"from"`
	// Name is the name of From.
	Name string `json:"name" msgpack:"name"`
	// Channels are the names of the channels.
	Channels []string `json:"channels" msgpack:"channels"`
	// Running is whether From runs.
	Running bool `json:"running" msgpack:"running"`
	// Emptied is whether From keeps no enabled entry, so that it cannot run.
	Emptied bool `json:"emptied" msgpack:"emptied"`
	// Refusal is why Writer.Take refuses the take, or empty when it does not.
	Refusal string `json:"refusal" msgpack:"refusal"`
}

// Takes returns what each task in tasks would take with Writer.Take from each task that
// is not in tasks and that visible allows. It allows every task when visible is nil. A
// task whose config is not complete, such as one with no device, takes and loses
// nothing.
func (s *Service) Takes(
	ctx context.Context,
	snap gorp.Snapshot,
	tasks []task.Key,
	visible func(resource.ID) bool,
) ([]Take, error) {
	m := &mover{svc: s, visible: visible, snap: snap}
	var takes []Take
	for _, key := range tasks {
		shares, err := m.shares(ctx, key, func(from task.Key) bool {
			return !slices.Contains(tasks, from) &&
				(visible == nil || visible(task.ResourceID(from)))
		})
		if errors.Is(err, validate.ErrValidation) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, sh := range shares {
			if len(sh.channels) == 0 {
				continue
			}
			t := Take{
				Task: key, From: sh.from.Key, Name: sh.from.Name, Emptied: sh.emptied,
			}
			for _, ch := range sh.channels {
				name, err := m.name(ctx, channel.ResourceID(ch), "a channel")
				if err != nil {
					return nil, err
				}
				t.Channels = append(t.Channels, name)
			}
			t.Refusal = sh.refusal
			takes = append(takes, t)
		}
	}
	running, err := task.Running(
		ctx, snap, s.cfg.Status, lo.Map(takes, func(t Take, _ int) task.Key {
			return t.From
		}),
	)
	if err != nil {
		return nil, err
	}
	for i := range takes {
		takes[i].Running = slices.Contains(running, takes[i].From)
	}
	return takes, nil
}

// Take removes, from the tasks in from, each enabled entry that writes a channel that
// an enabled entry of the task with key writes too. An entry of an output leaves with
// both its channels. It returns the running tasks that keep no enabled entry, to stop,
// and the other running tasks that lost one, to deploy again. A task in from that
// writes none of the channels keeps its config.
//
// Take returns an error wrapping validate.ErrValidation when an entry also holds a
// channel that the task with key does not hold, other than its raw readings, or when
// the config of one of the tasks is not complete. It returns one wrapping
// query.ErrNotFound when no task has key, or one of from.
func (w Writer) Take(
	ctx context.Context,
	key task.Key,
	from []task.Key,
) (stop, deploy []task.Key, err error) {
	m := &mover{Writer: w, snap: w.tx}
	for _, k := range from {
		if _, err = m.load(ctx, k); err != nil {
			return nil, nil, err
		}
	}
	shares, err := m.shares(ctx, key, func(k task.Key) bool {
		return slices.Contains(from, k)
	})
	if err != nil {
		return nil, nil, err
	}
	if err = errors.Join(lo.Map(shares, func(sh share, _ int) error {
		if sh.refusal == "" {
			return nil
		}
		return validate.Errorf("%s", sh.refusal)
	})...); err != nil {
		return nil, nil, err
	}
	tasks := m.svc.cfg.Task.NewWriter(m.tx)
	for _, sh := range shares {
		if _, err = tasks.Apply(ctx, sh.from.Key, sh.edits...); err != nil {
			return nil, nil, err
		}
	}
	running, err := task.Running(
		ctx, m.tx, m.svc.cfg.Status, lo.Map(shares, func(sh share, _ int) task.Key {
			return sh.from.Key
		}),
	)
	if err != nil {
		return nil, nil, err
	}
	for _, sh := range shares {
		switch {
		case !slices.Contains(running, sh.from.Key):
		case sh.emptied:
			stop = append(stop, sh.from.Key)
		default:
			deploy = append(deploy, sh.from.Key)
		}
	}
	return stop, deploy, nil
}

// share is the channels that a task writes and that another one writes too.
type share struct {
	from *loaded
	// channels are in the order of the config of from. There are none when the config
	// is not complete.
	channels channel.Keys
	// edits take the channels out of the config of from.
	edits []task.Action
	// emptied is whether edits leave from no enabled entry.
	emptied bool
	// refusal is why the channels cannot leave, or empty.
	refusal string
}

// shares returns what each other task that from allows shares with the task with key.
func (m *mover) shares(
	ctx context.Context,
	key task.Key,
	from func(task.Key) bool,
) ([]share, error) {
	to, err := m.load(ctx, key)
	if err != nil {
		return nil, err
	}
	slots, err := to.store.Slots(ctx, m.snap, key)
	if err != nil {
		return nil, err
	}
	var (
		holds   = make(set.Set[channel.Key], len(slots))
		writes  = make(set.Set[channel.Key], len(slots))
		writers []*loaded
	)
	for _, s := range slots {
		if s.Disabled || s.Channel == 0 {
			continue
		}
		holds.Add(s.Channel)
		if s.Command || writes.Contains(s.Channel) {
			continue
		}
		writes.Add(s.Channel)
		users, err := m.users(ctx, channel.ResourceID(s.Channel))
		if err != nil {
			return nil, err
		}
		for _, l := range users {
			if l.Key != key && from(l.Key) && !slices.Contains(writers, l) {
				writers = append(writers, l)
			}
		}
	}
	var out []share
	for _, l := range writers {
		sh, err := m.share(ctx, l, writes, holds)
		if err != nil {
			return nil, err
		}
		if len(sh.channels) > 0 || sh.refusal != "" {
			out = append(out, sh)
		}
	}
	return out, nil
}

// share returns which of the channels in writes an enabled entry of l writes. holds
// are all the channels that the other task uses.
func (m *mover) share(
	ctx context.Context,
	l *loaded,
	writes, holds set.Set[channel.Key],
) (share, error) {
	slots, err := l.store.Slots(ctx, m.snap, l.Key)
	if errors.Is(err, validate.ErrValidation) {
		// The path of the error is a field of l, not of the task that takes.
		return share{
			from:    l,
			refusal: fmt.Sprintf("%s is not complete: %s", l.Name, err),
		}, nil
	}
	if err != nil {
		return share{}, err
	}
	var (
		sh = share{from: l}
		// entries and dropped are what leaves: whole entries, and single channels.
		entries = make(set.Set[string])
		dropped = make(set.Set[channel.Key])
		drops   []task.SetPayload
	)
	for i, s := range slots {
		if s.Disabled || s.Command || !writes.Contains(s.Channel) {
			continue
		}
		sh.channels = append(sh.channels, s.Channel)
		dropped.Add(s.Channel)
		with := slots[i : i+1]
		switch {
		case s.RawOf:
			with = slots[i-1 : i+1]
		case s.Drop == nil:
			with = lo.Filter(slots, func(o config.Slot, _ int) bool {
				return slices.Equal(o.Path[:2], s.Path[:2])
			})
		}
		if sh.refusal, err = m.refuseSplit(ctx, l, s, with, holds); err != nil {
			return share{}, err
		}
		if sh.refusal != "" {
			return sh, nil
		}
		if i+1 < len(slots) && slots[i+1].RawOf {
			dropped.Add(slots[i+1].Channel)
		}
		switch {
		case s.RawOf:
			// The readings leave with their input.
		case s.Drop != nil:
			path, value := s.Drop()
			at := slices.IndexFunc(drops, func(d task.SetPayload) bool {
				return slices.Equal(d.Path, path)
			})
			if at < 0 {
				at = len(drops)
				drops = append(drops, task.SetPayload{Path: path})
			}
			drops[at].Value = value
		case !entries.Contains(s.Path[1]):
			entries.Add(s.Path[1])
			sh.edits = append(sh.edits, leaveList(s.Path[:2]))
		}
	}
	for _, d := range drops {
		if d.Value == nil {
			sh.edits = append(sh.edits, leaveList(d.Path[:len(d.Path)-1]))
			continue
		}
		d.Path = append([]string{"config"}, d.Path...)
		sh.edits = append(sh.edits, task.NewSetAction(d))
	}
	sh.emptied = lo.EveryBy(l.points, func(p config.Point) bool {
		return p.Disabled || entries.Contains(p.Entry) || dropped.Contains(p.Channel)
	})
	return sh, nil
}

// leaveList returns the action that removes the list entry at path in a config.
func leaveList(path []string) task.Action {
	last := len(path) - 1
	return task.NewRemoveAction(task.RemovePayload{
		Path: append([]string{"config"}, path[:last]...), Key: path[last],
	})
}

// refuseSplit returns why s cannot leave l: one of with, the slots that leave with it,
// has a channel that holds lacks. It returns an empty text when s can leave. Raw
// readings leave with their input.
func (m *mover) refuseSplit(
	ctx context.Context,
	l *loaded,
	s config.Slot,
	with []config.Slot,
	holds set.Set[channel.Key],
) (refusal string, err error) {
	other, split := lo.Find(with, func(o config.Slot) bool {
		return !o.RawOf && o.Channel != 0 && !holds.Contains(o.Channel)
	})
	if !split {
		return "", nil
	}
	in, err := m.name(ctx, task.ResourceID(l.Key), "Another task")
	if err != nil {
		return "", err
	}
	taken, err := m.name(ctx, channel.ResourceID(s.Channel), "a channel")
	if err != nil {
		return "", err
	}
	kept, err := m.name(ctx, channel.ResourceID(other.Channel), "another channel")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(
		"%s uses %s together with %s. Select both here, or change it there first.",
		in, taken, kept,
	), nil
}
