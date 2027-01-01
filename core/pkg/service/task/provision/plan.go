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
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// change is what a deploy does to the channel of a slot.
type change uint8

const (
	changeNone change = iota
	changeCreate
	changeEdit
)

// step is a slot and its channel as the deploy leaves it.
type step struct {
	slot config.Slot
	// channel is the channel that the slot holds. When it holds none, it is the channel
	// that a deploy makes, with no handle while none is known.
	channel channel.Channel
	// prev is the channel that the slot holds, as it is stored before the deploy.
	prev   channel.Channel
	change change
	// edits are what a changeEdit applies to the channel.
	edits []channel.Action
	// folder is where a new channel goes.
	folder folder
	// err refuses the deploy.
	err error
}

// folder is a place for new channels: a channel folder, or the top level.
type folder struct {
	// prefix is the path of the folder and a '.', as the name of the slot gives it. It
	// is empty when the name gives no folder.
	prefix string
	// path is prefix as a deploy leaves it: the handle of each folder and a '.'.
	path string
	// group is the deepest folder that exists, or nil for the top level.
	group *group.Key
	// project is the project of the new channels, or nil for Global.
	project *project.Key
	// missing holds the folders below group that the deploy creates.
	missing []group.Group
	// taken holds the handles that earlier slots take there, in the form of
	// handle.Fold.
	taken set.Set[channel.Handle]
}

// Slots returns the slots of the stored config of t as the next Apply leaves them. A
// slot that Apply refuses is there too, with what is known of it. A task that cannot
// deploy yet has none.
func (s *Service) Slots(
	ctx context.Context,
	snap gorp.Snapshot,
	t task.Task,
) ([]task.ChannelSlot, error) {
	steps, err := s.plan(ctx, snap, t, false)
	if err != nil {
		return nil, errors.Skip(err, validate.ErrValidation)
	}
	// A later slot can change the type of a channel that an earlier one holds.
	types := make(map[channel.Key]telem.DataType, len(steps))
	for _, st := range steps {
		types[st.channel.Key()] = st.channel.DataType
	}
	return lo.Map(steps, func(st step, _ int) task.ChannelSlot {
		out := task.ChannelSlot{
			Path:    slices.Concat([]string{"config"}, st.slot.Path),
			Accepts: st.slot.Accepts,
			Unit:    st.slot.Unit,
		}
		if key := st.channel.Key(); key != 0 {
			out.Channel, out.DataType = new(key), new(types[key])
			if st.slot.Unit == "" && st.prev.UnitText() != "" {
				out.UnitKey = new(st.prev.Unit)
			} else if k, ok := st.prev.Distribution().FindUnit(st.slot.Unit); ok {
				out.UnitKey = new(channel.UnitKey(k))
			}
			return out
		}
		if out.Name = st.channel.Handle; out.Name != "" {
			out.Name = st.folder.path + out.Name
		}
		if st.change == changeCreate && st.err == nil {
			out.DataType = new(st.channel.DataType)
		}
		return out
	}), nil
}

// Changes returns what the next Apply of each task of keys, in that order, changes in
// the channels that snap holds. correctUnits is as in Writer.CorrectUnits. A task with
// a slot that refuses the deploy changes none. Changes returns an error wrapping
// query.ErrNotFound when a task does not exist.
func (s *Service) Changes(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []task.Key,
	correctUnits bool,
) (channel.Changes, error) {
	var changes channel.Changes
	for _, key := range keys {
		t, err := s.retrieve(ctx, snap, key)
		if err != nil {
			return nil, err
		}
		steps, err := s.checkedPlan(ctx, snap, t, correctUnits)
		if errors.Is(err, validate.ErrValidation) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, st := range steps {
			if st.change == changeEdit {
				changes = changes.With(st.prev, st.channel)
			}
		}
	}
	return changes, nil
}

// checkedPlan returns what plan returns, or the error of a slot that refuses the
// deploy.
func (s *Service) checkedPlan(
	ctx context.Context,
	snap gorp.Snapshot,
	t task.Task,
	correctUnits bool,
) ([]step, error) {
	steps, err := s.plan(ctx, snap, t, correctUnits)
	if err != nil {
		return nil, err
	}
	for _, st := range steps {
		if st.err != nil {
			return nil, st.err
		}
	}
	if err := errors.Join(
		checkKeys(steps), checkTypes(steps), checkShared(steps),
	); err != nil {
		return nil, err
	}
	return steps, nil
}

// plan returns what a deploy of t does to each of its slots. It writes nothing.
func (s *Service) plan(
	ctx context.Context,
	snap gorp.Snapshot,
	t task.Task,
	correctUnits bool,
) ([]step, error) {
	slots, err := s.slots(ctx, snap, t)
	if err != nil {
		return nil, err
	}
	stored, err := s.channels(ctx, snap, slots)
	if err != nil {
		return nil, err
	}
	p := planner{
		svc:          s,
		task:         t,
		stored:       stored,
		folders:      make(map[string]folder),
		taken:        make(map[place]set.Set[channel.Handle]),
		correctUnits: correctUnits,
	}
	steps := make([]step, 0, len(slots))
	for i, slot := range slots {
		if !slot.RawOf || p.hasRaw(slots[i-1]) {
			steps = append(steps, step{slot: slot, prev: stored[slot.Channel]})
		}
	}
	// The names of disabled slots come last, so they move no name that a deploy uses.
	for _, disabled := range []bool{false, true} {
		for i := range steps {
			st := &steps[i]
			if st.slot.Disabled != disabled {
				continue
			}
			var input *step
			if st.slot.RawOf {
				input = &steps[i-1]
			}
			if err = p.settle(ctx, snap, st, input); err != nil {
				return nil, err
			}
			if disabled {
				st.change, st.err = changeNone, nil
			}
		}
	}
	return steps, nil
}

// slots returns the slots of the stored config of t, each with the unit that t states.
func (s *Service) slots(
	ctx context.Context,
	snap gorp.Snapshot,
	t task.Task,
) ([]config.Slot, error) {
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
	return slots, s.stateUnits(ctx, snap, slots)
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
			err := validate.Errorf(
				"%s and %s have the same key, so neither can get a new channel. Remove "+
					"both, add them again with the channels they had, then deploy the task.",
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
	name := st.channel.Handle
	if name == "" {
		name = cmp.Or(st.slot.Name, st.slot.Default)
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
		err := validate.Errorf(
			"%s and %s both use channel %s. Give each its own channel, or switch one "+
				"off, then deploy the task.",
			other.Entry,
			s.Entry,
			st.channel.Handle,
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
	return unit.Measures(st.channel.DataType) && unit.Measures(st.slot.DataType)
}

// checkTypes returns a path error on each enabled slot of steps that keeps a channel
// that the slot does not take.
func checkTypes(steps []step) error {
	var errs []error
	for _, st := range steps {
		if st.slot.Disabled || fits(st) {
			continue
		}
		errs = append(errs, slotError(validate.Errorf(
			"channel %s holds %s, but %s needs %s. Pick another channel or Create channel, "+
				"then deploy the task.",
			st.channel.Handle,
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
	// stored holds the channels that the slots hold.
	stored map[channel.Key]channel.Channel
	// folders holds the folders that earlier slots name, by prefix.
	folders map[string]folder
	// taken holds the handles that earlier slots take in each place, in the form of
	// handle.Fold.
	taken map[place]set.Set[channel.Handle]
	// correctUnits is as in Writer.CorrectUnits.
	correctUnits bool
}

// place tells the folder of new channels apart from others. Two prefixes can name one.
type place struct {
	group group.Key
	// missing holds the handles of the folders below group that do not exist, joined by
	// '.'.
	missing string
}

// hasRaw reports whether the input slot can have a slot for its raw readings, which a
// channel of text has not.
func (p planner) hasRaw(input config.Slot) bool {
	dataType := input.DataType
	if ch, ok := p.stored[input.Channel]; ok {
		dataType = ch.DataType
	}
	// The type is empty while the entry does not say what it reads.
	return dataType == "" || unit.Measures(dataType)
}

// settle sets the channel, the change, and the error of st. input is the step whose raw
// readings st saves, or nil.
func (p planner) settle(
	ctx context.Context,
	snap gorp.Snapshot,
	st, input *step,
) error {
	if input != nil {
		followInput(&st.slot, input.channel)
	}
	if st.slot.NotReady != nil {
		st.err = validate.PathedError(st.slot.NotReady, "config")
	}
	if ch, ok := p.stored[st.slot.Channel]; ok {
		p.keep(st, ch)
		return nil
	}
	return p.create(ctx, snap, st, input)
}

// keep gives st the channel ch, which its slot holds, with the data type of the slot
// when the slot can change it, and with the unit that the slot states.
func (p planner) keep(st *step, ch channel.Channel) {
	st.channel = ch
	if st.slot.Disabled {
		return
	}
	if st.slot.Misfit == config.MisfitChange && !fits(*st) && bothNumbers(*st) {
		st.channel.DataType = st.slot.DataType
		st.edits = append(st.edits, channel.NewSetAction(channel.SetPayload{
			Path: []string{"data_type"}, Value: st.slot.DataType,
		}))
	}
	p.takeUnit(st)
	if len(st.edits) > 0 {
		st.change = changeEdit
		// A later slot of the same channel starts from the new one.
		p.stored[st.slot.Channel] = st.channel
	}
}

// create gives st a new channel with a free handle, beside the channel of input or, for
// a nil input, in the folder that the name of the slot gives. The name gives the
// handle, and stays as the name of the channel when the two differ. The channel has no
// handle when its slot has no name, when the name gives none, or when it cannot go into
// the folder.
func (p planner) create(
	ctx context.Context,
	snap gorp.Snapshot,
	st, input *step,
) error {
	st.change = changeCreate
	st.channel = channel.Channel{DataType: st.slot.DataType, Virtual: st.slot.Virtual}
	at := strings.LastIndex(st.slot.Name, string(channel.PathSeparator)) + 1
	prefix, name := st.slot.Name[:at], cmp.Or(st.slot.Name[at:], st.slot.Default)
	if input != nil {
		st.err = input.err
	} else if name == "" && st.err == nil && st.slot.Unnamed != nil {
		st.err = validate.PathedError(st.slot.Unnamed, "config")
	}
	p.takeUnit(st)
	if name == "" {
		return nil
	}
	f, err := p.folderFor(ctx, snap, prefix, input)
	if errors.Is(err, validate.ErrValidation) {
		if st.err == nil {
			st.err = nameError(err, st.slot)
		}
		return nil
	}
	if err != nil {
		return err
	}
	st.folder, st.channel.Group, st.channel.Project = f, f.group, f.project
	h := handle.From(name, "")
	if h != name {
		st.channel.Name = name
	}
	if h == "" {
		return nil
	}
	free, err := p.svc.cfg.Channel.FreeHandle(
		ctx,
		snap,
		f.project,
		channel.Place{Group: f.group, Missing: f.missing, Handle: h},
		f.taken,
	)
	if err != nil {
		return err
	}
	st.channel.Handle = free
	if !st.slot.Disabled {
		f.taken.Add(handle.Fold(free))
	}
	return nil
}

// folderFor returns the folder of a new channel: the one that holds the channel of
// input, or for a nil input, the one at prefix.
func (p planner) folderFor(
	ctx context.Context,
	snap gorp.Snapshot,
	prefix string,
	input *step,
) (folder, error) {
	switch {
	case input == nil:
		return p.folderAt(ctx, snap, prefix)
	case input.channel.Key() == 0:
		return input.folder, nil
	default:
		return p.sharing(folder{
			group: input.channel.Group, project: input.channel.Project,
		}), nil
	}
}

// folderAt returns the folder that prefix names, or for an empty prefix, the Core-wide
// top level.
func (p planner) folderAt(
	ctx context.Context,
	snap gorp.Snapshot,
	prefix string,
) (folder, error) {
	if f, ok := p.folders[prefix]; ok {
		return f, nil
	}
	f := folder{}
	if prefix != "" {
		var err error
		if f, err = p.namedFolder(ctx, snap, prefix); err != nil {
			return folder{}, err
		}
	}
	f = p.sharing(f)
	p.folders[prefix] = f
	return f, nil
}

// namedFolder returns the folder that prefix, which is not empty, names.
func (p planner) namedFolder(
	ctx context.Context,
	snap gorp.Snapshot,
	prefix string,
) (folder, error) {
	at, err := p.svc.cfg.Channel.PlaceAt(
		ctx, snap, lo.FromPtr(p.task.Project), prefix,
	)
	if err != nil {
		return folder{}, err
	}
	f := folder{
		prefix:  prefix,
		group:   at.Group,
		missing: at.Missing,
		project: p.task.Project,
	}
	if f.group != nil {
		f.project, err = project.GroupProject(
			ctx, snap, f.group, resource.TypeChannel,
		)
		if err != nil {
			return folder{}, err
		}
	}
	if f.path, err = pathOf(ctx, snap, f); err != nil {
		return folder{}, err
	}
	return f, nil
}

// pathOf returns the path of f: the handle of each folder and a '.'.
func pathOf(ctx context.Context, snap gorp.Snapshot, f folder) (string, error) {
	var above group.Path
	if f.group != nil {
		paths, err := group.Paths(ctx, snap, *f.group)
		if err != nil {
			return "", err
		}
		above = paths[*f.group]
	}
	// A path with no handle ends in the '.' that the handle of a channel goes after.
	return channel.PathTexts([]channel.Path{
		{Folders: slices.Concat(above, f.missing)},
	})[0], nil
}

// sharing returns f with the handles that earlier slots take in its place.
func (p planner) sharing(f folder) folder {
	at := place{
		group:   lo.FromPtr(f.group),
		missing: channel.PathTexts([]channel.Path{{Folders: f.missing}})[0],
	}
	if _, ok := p.taken[at]; !ok {
		p.taken[at] = make(set.Set[channel.Handle])
	}
	f.taken = p.taken[at]
	return f
}

// followInput fills raw, the slot of the raw readings of input, from input. It gives
// raw no name while input has none.
func followInput(raw *config.Slot, input channel.Channel) {
	if input.Handle != "" {
		raw.Default = strings.TrimSuffix(input.Handle, "_scaled") + "_raw"
	}
	raw.Virtual = input.Virtual
	raw.Accepts = config.FloatTypes()
	switch {
	case input.DataType == "":
	case slices.Contains(raw.Accepts, input.DataType):
		raw.DataType = input.DataType
	default:
		// Volts need the fraction that an integer drops.
		raw.DataType = telem.Float64T
		raw.Accepts = append(raw.Accepts, input.DataType)
	}
}
