// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"unicode/utf8"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, deletes, and renames channels within a single transaction. A create
// makes no storage. It deletes the storage of deleted channels after the commit, and a
// failed storage delete raises a status. Obtain one from Service.NewWriter. A Writer is
// not safe for concurrent use.
type Writer struct {
	svc        *Service
	tx         gorp.Tx
	dispatcher actions.Dispatcher[Key, Action]
	// deploy is whether ForDeploy made the writer.
	deploy bool
}

// Announce attaches acts to the transaction of w for the channel with key without
// applying them, as one batch, and returns the ID of the batch. They carry fields that
// the channel does not store to the clients that read them from it.
func (w Writer) Announce(key Key, acts ...Action) uint64 {
	return w.dispatcher.Attach(w.tx, key, acts...)
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// ForDeploy returns a copy of the writer for the deploy of a task, which opens its
// writers again after the edits and names the units that it states. A unit then changes
// while a writer that names none has the channel open.
func (w Writer) ForDeploy() Writer {
	w.deploy = true
	return w
}

type createOptions struct {
	retrieveIfNameExists bool
	// builtin is true when Declare creates the channels, which the channel limit does
	// not count.
	builtin bool
	// replacesCounted is true when each channel takes the place of a counted channel
	// that the same transaction deletes, so the limit cannot refuse it.
	replacesCounted bool
}

// limited reports whether the channel limit counts ch.
func (o createOptions) limited(ch Channel) bool { return !o.builtin && !ch.Virtual }

// CreateOption configures the behavior of a Create or CreateMany call.
type CreateOption func(*createOptions)

// RetrieveIfNameExists returns a CreateOption that, when a channel with the same name
// in the same folder already exists, populates the provided channel from the existing
// record instead of returning an error. A channel with no group matches a channel at
// the top of its project, or at the top of Global when it names none. A provided
// channel whose key holds a stored channel of the same name takes that channel, in any
// folder.
func RetrieveIfNameExists() CreateOption {
	return func(o *createOptions) { o.retrieveIfNameExists = true }
}

// SetGroup applies a set of the group to each channel with keys, moving it into g, or
// for nil out of its group to the top of its project, or of Global when it has none.
func (w Writer) SetGroup(ctx context.Context, g *group.Key, keys ...Key) error {
	act := NewSetAction(SetPayload{Path: []string{"group"}, Value: g})
	for _, k := range keys {
		if _, err := w.Apply(ctx, k, act); err != nil {
			return err
		}
	}
	return nil
}

// MoveToTop moves each channel with keys out of any group to the top of the project p,
// or of Global for nil, as Apply does.
func (w Writer) MoveToTop(ctx context.Context, p *project.Key, keys ...Key) error {
	out := NewSetAction(SetPayload{Path: []string{"group"}, Value: (*group.Key)(nil)})
	for _, k := range keys {
		if _, err := w.Apply(ctx, k, out, projectAction(p)); err != nil {
			return err
		}
	}
	return nil
}

// Apply applies the actions to the channel with the given key and attaches them to the
// transaction of w, with any actions it computes, which it returns. A rename writes
// only the channel record. A move into a group also moves the channel into the project
// of the group, or out of its project when the group is global, whatever project acts
// name. A move into another project moves it out of its group. Apply returns an error
// wrapping validate.ErrValidation for an invalid action or result, and
// query.ErrNotFound when no channel has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var prev Channel
	if err := gorp.BindValue(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](key)), &prev).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	acts = normalizeActions(acts)
	next, err := Reduce(prev, acts...)
	if err != nil {
		return nil, err
	}
	typed := next.DataType != prev.DataType
	if typed {
		if err = w.checkDataType(ctx, prev, next.DataType); err != nil {
			return nil, err
		}
	}
	next, computed, err := w.svc.Place(ctx, w.tx, prev, next)
	if err != nil {
		return nil, err
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}
	if err = validateDescription(next); err != nil {
		return nil, err
	}
	if next.Name != prev.Name {
		if err = w.svc.checkRename(prev, next.Name, false); err != nil {
			return nil, validate.PathedError(err, "0")
		}
	}
	if next.Name != prev.Name || !sameGroup(prev.Group, next.Group) {
		if err = checkPath(next.Group, next.Name); err != nil {
			return nil, validate.PathedError(err, "0", "name")
		}
	}
	// One write of the name and the place checks the name at the new place.
	if err = w.svc.table.NewCreate().Entry(&next).Exec(ctx, w.tx); err != nil {
		return nil, nameTaken(err, siblings([]Channel{next}))
	}
	if next.Unit != prev.Unit && !w.deploy {
		w.claimUnit(next)
	}
	if typed && !setsDataType(acts) {
		computed = append(computed, dataTypeAction(next.DataType))
	}
	if slices.ContainsFunc(acts, func(a Action) bool {
		return a.Type == ActionTypeSetUnit
	}) {
		computed = append(computed, unitActions(next)...)
	}
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, computed)...)
	if typed {
		if err = w.dataTypeChanged(ctx, key, next.DataType); err != nil {
			return nil, err
		}
	}
	return computed, w.unitsEdited(ctx, prev, next, acts)
}

// unitsEdited runs unitsChanged for each of acts, the edits that made prev into next,
// that changes the units. The hooks read the channel in the transaction, so each step
// of several is stored before its hooks run. A label that a later edit leaves then
// still reaches the numbers that it names.
func (w Writer) unitsEdited(
	ctx context.Context,
	prev, next Channel,
	acts []Action,
) error {
	acts = lo.Filter(acts, func(a Action, _ int) bool {
		return a.Type == ActionTypeSetUnit || a.Type == ActionTypeLabelUnit
	})
	whole := Change{Prev: prev, Next: next}
	for _, act := range acts {
		edited, err := Reduce(prev, act)
		if err != nil {
			return err
		}
		step := next
		step.Unit, step.Units = edited.Unit, edited.Units
		if len(acts) > 1 {
			if err = w.svc.table.NewCreate().Entry(&step).Exec(ctx, w.tx); err != nil {
				return err
			}
		}
		if err = w.unitsChanged(ctx, prev, step); err != nil {
			return err
		}
		prev = step
	}
	f := w.svc.cfg.CheckUnit
	if f == nil || len(acts) == 0 {
		return nil
	}
	return validate.PathedError(f(ctx, w.tx, whole, w.deploy), "unit")
}

// claimUnit makes the commit of w fail while a writer that names no unit for c has it
// open, since that writer stores its next samples in the old unit. A writer that opens
// during the commit waits for it.
func (w Writer) claimUnit(c Channel) {
	if !isStored(c) {
		return
	}
	var release func()
	gorp.BeforeCommit(w.tx, func(context.Context) error {
		var err error
		release, err = w.svc.cfg.Framer.ClaimUnit(c.Key())
		return validate.PathedError(err, "unit")
	})
	gorp.AfterEnd(w.tx, func(bool) {
		if release != nil {
			release()
		}
	})
}

// checkDataType checks that the data type of prev may change to dt, as checkTypeChange
// does. The data type of a calculated channel follows its calculation.
func (w Writer) checkDataType(
	ctx context.Context,
	prev Channel,
	dt telem.DataType,
) error {
	if err := w.checkTypeChange(prev, dt); err != nil {
		return err
	}
	if w.svc.cfg.Outputs == nil {
		return nil
	}
	outputs, err := w.svc.cfg.Outputs(ctx, w.tx)
	if err != nil {
		return err
	}
	if slices.Contains(outputs, prev.Key()) {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"cannot change the data type of calculated channel %q, which its "+
				"calculation sets",
			prev.Name,
		), "data_type")
	}
	return nil
}

// checkTypeChange returns a path error on the data type, wrapping
// validate.ErrValidation, when the data type of c cannot change to dt: c is a built-in
// channel, or dt is not a known data type.
func (w Writer) checkTypeChange(c Channel, dt telem.DataType) error {
	var err error
	switch {
	case w.svc.IsBuiltin(c.Key()):
		err = errors.Wrapf(
			validate.ErrValidation,
			"cannot change the data type of built-in channel %q",
			c.Name,
		)
	case telem.CodeOf(dt) == telem.DataTypeCodeUnknown:
		err = errors.Wrapf(validate.ErrValidation, "unknown data type %q", dt)
	}
	return validate.PathedError(err, "data_type")
}

// setsDataType reports whether acts hold a set of the data type path.
func setsDataType(acts []Action) bool {
	return slices.ContainsFunc(acts, func(a Action) bool {
		return a.Set != nil && slices.Equal(a.Set.Path, []string{"data_type"})
	})
}

// dataTypeChanged runs the DataTypeChanged hook of the Service for the channel with
// key, which now has the data type dt.
func (w Writer) dataTypeChanged(
	ctx context.Context, key Key, dt telem.DataType,
) error {
	if f := w.svc.cfg.DataTypeChanged; f != nil {
		return f(ctx, w.tx, key, dt)
	}
	return nil
}

// Place returns next, an edit of the channel prev, with the group and the project that
// Writer.Apply stores for it, and the actions that this adds to the edit, as seen by
// snap. A group and a project that disagree settle as project.Place says. It returns an
// error wrapping validate.ErrValidation for a move of a built-in channel, and for a
// group that does not exist or cannot hold a channel.
func (s *Service) Place(
	ctx context.Context,
	snap gorp.Snapshot,
	prev, next Channel,
) (Channel, []Action, error) {
	moved := !sameGroup(prev.Group, next.Group) ||
		lo.FromPtr(prev.Project) != lo.FromPtr(next.Project)
	if moved && s.IsBuiltin(prev.Key()) {
		return Channel{}, nil, errors.Wrapf(
			validate.ErrValidation,
			"can't move built-in channel %q",
			prev.Name,
		)
	}
	placed, added, err := project.Place(
		ctx,
		snap,
		resource.TypeChannel,
		project.Placement{Group: prev.Group, Project: prev.Project},
		project.Placement{Group: next.Group, Project: next.Project},
		newSetAction,
		newRemoveAction,
	)
	if err != nil {
		return Channel{}, nil, err
	}
	next.Group, next.Project = placed.Group, placed.Project
	return next, added, nil
}

// setProject moves channels, as the store holds them, into p, or makes them global when
// p is nil, and attaches the action of each. The caller passes no built-in channel.
func (w Writer) setProject(
	ctx context.Context,
	p *project.Key,
	channels []Channel,
) error {
	moving := lo.Filter(channels, func(c Channel, _ int) bool {
		return lo.FromPtr(c.Project) != lo.FromPtr(p)
	})
	if len(moving) == 0 {
		return nil
	}
	for i := range moving {
		moving[i].Project = p
	}
	if err := w.svc.table.NewCreate().
		Entries(new(lo.ToSlicePtr(moving))).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, c := range moving {
		w.dispatcher.Attach(w.tx, c.Key(), projectAction(p))
	}
	return nil
}

// projectAction returns the action that moves a channel into the project p, or makes it
// global when p is nil.
func projectAction(p *project.Key) Action {
	if p == nil {
		return newRemoveAction(patch.Remove{Key: "project"})
	}
	return newSetAction(patch.Set{Path: []string{"project"}, Value: *p})
}

// dataTypeAction returns the action that sets the data type of a channel to dt.
func dataTypeAction(dt telem.DataType) Action {
	return NewSetAction(SetPayload{Path: []string{"data_type"}, Value: dt})
}

// unitActions returns the actions that give clients the units of c and the entry that
// new samples take. The paths name the fields that a client reads, and Apply refuses
// them. The units go first, because the text of the entry comes from them.
func unitActions(c Channel) []Action {
	return []Action{
		NewSetAction(SetPayload{Path: []string{"units"}, Value: c.Units}),
		NewSetAction(SetPayload{Path: []string{"unit_key"}, Value: c.Unit}),
	}
}

// Create creates a single channel, as CreateMany does.
func (w Writer) Create(ctx context.Context, c *Channel, opts ...CreateOption) error {
	channels := []Channel{*c}
	if err := w.CreateMany(ctx, &channels, opts...); err != nil {
		return err
	}
	*c = channels[0]
	return nil
}

// CreateMany creates multiple channels, and the Core assigns the key of each. A channel
// in a group takes the project of the group, and fails when it names another project.
// The error of a failed channel is a validate.PathError whose path starts with the
// position of the channel in channels.
func (w Writer) CreateMany(
	ctx context.Context, channels *[]Channel, opts ...CreateOption,
) error {
	if len(*channels) == 0 {
		return nil
	}
	var o createOptions
	for _, opt := range opts {
		opt(&o)
	}
	return w.create(ctx, *channels, o)
}

// ChangeDataType persists dataType to the existing channel with the given key and
// attaches a set of the data type. It is the write path of the calculation graph, which
// derives the data type of each calculation output, and of an import, so unlike Apply
// it does not refuse a calculated channel. It returns an error wrapping
// validate.ErrValidation for a built-in channel or an unknown data type.
func (w Writer) ChangeDataType(
	ctx context.Context, key Key, dataType telem.DataType,
) error {
	if err := w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Channel](key)).
		ChangeErr(func(_ gorp.Context, c *Channel) (*Channel, error) {
			if err := w.checkTypeChange(*c, dataType); err != nil {
				return nil, err
			}
			c.DataType = dataType
			if err := c.Validate(); err != nil {
				return nil, err
			}
			return c, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, dataTypeAction(dataType))
	return w.dataTypeChanged(ctx, key, dataType)
}

// Delete deletes the channel with the given key, along with its storage. Unless
// allowBuiltin is true, deleting a built-in channel returns an error. When a writer
// holds the channel, the commit of the transaction fails with an error that wraps
// cesium.ErrOpen. Delete fails as Service.CheckOwedTimes does.
func (w Writer) Delete(ctx context.Context, key Key, allowBuiltin bool) error {
	return w.deleteMany(ctx, []Key{key}, allowBuiltin)
}

// deleteMany deletes the channels with the given keys, along with their storage.
// Unless allowBuiltin is true, deleting any built-in channel returns an error and no
// channels are deleted.
func (w Writer) deleteMany(ctx context.Context, keys []Key, allowBuiltin bool) error {
	if err := w.svc.checkDeletion(ctx, w.tx, keys, allowBuiltin); err != nil {
		return err
	}
	return w.delete(ctx, keys, nil)
}

// Replace moves each record that holds a channel that moves maps from, through a
// reference that only accepts, onto the channel that moves maps it to. It then deletes
// each channel that moves maps from, as Delete does. A record that holds a deleted
// channel through another reference keeps it or loses it by the delete rule of that
// reference. An empty moves does nothing. Replace returns an error wrapping
// validate.ErrValidation when a channel maps to itself, when moves maps from a built-in
// channel, or when only accepts a reference that cannot move its holders. It returns an
// error wrapping query.ErrNotFound when a channel in moves does not exist, and it fails
// as Delete does.
func (w Writer) Replace(
	ctx context.Context,
	moves map[Key]Key,
	only func(gorp.ReferenceID) bool,
) error {
	if len(moves) == 0 {
		return nil
	}
	from := slices.Sorted(maps.Keys(moves))
	if err := w.svc.checkDeletion(ctx, w.tx, from, false); err != nil {
		return err
	}
	if err := w.Retarget(ctx, moves, only); err != nil {
		return err
	}
	return w.delete(ctx, from, nil)
}

// DeletePlanned deletes the channels with keys and their storage by applying effects,
// which Service.PlanDelete returned with keys in the writer's transaction, instead of
// walking the records that hold them again. The caller must delete each holder in
// effects.Restricts first. When a writer holds one of the channels, the commit of the
// transaction fails with an error that wraps cesium.ErrOpen.
func (w Writer) DeletePlanned(
	ctx context.Context,
	keys Keys,
	effects gorp.DeleteEffects,
) error {
	return w.delete(ctx, keys, &effects)
}

// DeleteManyByNames deletes the top-level channels with the given names, compared in
// NFC. Unless allowBuiltin is true, deleting any built-in channel returns an error and
// no channels are deleted. When a writer holds one of the channels, the commit of the
// transaction fails with an error that wraps cesium.ErrOpen.
func (w Writer) DeleteManyByNames(
	ctx context.Context, names []string, allowBuiltin bool,
) error {
	places := make([]group.Sibling, len(names))
	for i, name := range names {
		places[i].Name = name
	}
	var res []Channel
	if err := w.svc.NewRetrieve().
		Where(MatchSiblings(places...)).
		Entries(&res).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	return w.deleteMany(ctx, KeysFromChannels(res), allowBuiltin)
}

// checkDeletion fails with a validation error when keys holds a built-in channel, as
// snap holds them, unless allowBuiltin is true.
func (s *Service) checkDeletion(
	ctx context.Context,
	snap gorp.Snapshot,
	keys Keys,
	allowBuiltin bool,
) error {
	if allowBuiltin {
		return nil
	}
	var deleted []Channel
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		SkipMissingKeys(), &deleted).
		Exec(ctx, snap); err != nil {
		return err
	}
	for _, c := range deleted {
		if s.IsBuiltin(c.Key()) {
			return errors.Wrapf(
				validate.ErrValidation,
				"can't delete built-in channel %q",
				c.Name,
			)
		}
	}
	return nil
}

// Rename renames the channel with the given key to newName, and attaches a rename
// action. Unless allowBuiltin is true, renaming a built-in channel returns an error. It
// checks only the new name, so it also renames a stored channel that a newer rule
// refuses, such as one with no data type.
func (w Writer) Rename(
	ctx context.Context, key Key, newName string, allowBuiltin bool,
) error {
	newName = normalizeName(newName)
	var place group.Sibling
	if err := w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Channel](key)).
		ChangeErr(func(_ gorp.Context, c *Channel) (*Channel, error) {
			if err := w.svc.checkRename(*c, newName, allowBuiltin); err != nil {
				return nil, validate.PathedError(err, "0")
			}
			if newName != c.Name {
				if err := checkPath(c.Group, newName); err != nil {
					return nil, validate.PathedError(err, "0", "name")
				}
			}
			c.Name = newName
			place = placeOf(*c)
			return c, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nameTaken(err, []group.Sibling{place})
	}
	w.dispatcher.Attach(w.tx, key, NewRenameAction(RenamePayload{Name: newName}))
	return nil
}

// create orchestrates channel creation: it validates names, resolves existing channels,
// allocates keys through the distribution allocator, and writes the rich channel
// records to the table.
func (w Writer) create(
	ctx context.Context,
	channels []Channel,
	opts createOptions,
) error {
	if err := w.validateCreate(ctx, channels); err != nil {
		return err
	}
	var keys Keys
	if opts.retrieveIfNameExists && slices.ContainsFunc(channels, func(c Channel) bool {
		return c.Key().Assigned()
	}) {
		keys = KeysFromChannels(channels)
	}
	prepareCreate(channels)
	var (
		stored set.Set[int]
		err    error
	)
	// Reset channels that already exist to their stored records.
	if opts.retrieveIfNameExists {
		if stored, err = w.svc.resetStored(ctx, w.tx, channels, keys); err != nil {
			return err
		}
	}
	if err := checkCreatedNames(channels, stored); err != nil {
		return err
	}
	written, err := w.allocateNew(ctx, channels, opts)
	if err != nil {
		return err
	}
	if err = w.heal(ctx, created(channels, written), nil); err != nil {
		return err
	}
	return w.attachCreates(ctx, channels, written)
}

// validateDescription returns a validation error when the description of ch is not
// valid UTF-8, which has no length in characters.
func validateDescription(ch Channel) error {
	if utf8.ValidString(ch.Description) {
		return nil
	}
	return validate.PathedError(validate.Errorf("must be valid UTF-8"), "description")
}

// validateCreate validates each channel and its group, and gives a channel in a group
// the project of the group. checkCreatedNames checks the names once the create knows
// which channels exist.
func (w Writer) validateCreate(ctx context.Context, channels []Channel) error {
	projects := make(map[group.Key]*project.Key)
	for i, ch := range channels {
		if err := ch.Validate(); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
		if err := validateDescription(ch); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
		if err := w.takeProject(ctx, &channels[i], projects); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
	}
	return nil
}

// takeProject gives ch, a new channel, the project of its group. projects keeps the
// project of each group that a create has read. It returns a validation error on the
// group field when the group cannot hold a channel or ch names another project.
func (w Writer) takeProject(
	ctx context.Context,
	ch *Channel,
	projects map[group.Key]*project.Key,
) error {
	if ch.Group == nil {
		return nil
	}
	p, ok := projects[*ch.Group]
	if !ok {
		var err error
		if p, err = project.GroupProject(
			ctx, w.tx, ch.Group, resource.TypeChannel,
		); err != nil {
			return err
		}
		projects[*ch.Group] = p
	}
	if ch.Project != nil && *ch.Project != lo.FromPtr(p) {
		return project.ValidateGroup(
			ctx, w.tx, ch.Project, ch.Group, resource.TypeChannel,
		)
	}
	ch.Project = p
	return nil
}

// checkCreatedNames puts the name of each channel that the create writes in NFC and
// checks it against the name rule. A channel at a position in stored keeps the name of
// its stored record, which a Core that ran with the old flag may have made. The sibling
// index refuses a name that another channel holds in its folder when the create writes.
func checkCreatedNames(channels []Channel, stored set.Set[int]) error {
	for i := range channels {
		if stored.Contains(i) {
			continue
		}
		channels[i].Name = normalizeName(channels[i].Name)
		if err := checkSegment(channels[i].Name); err != nil {
			return validate.PathedError(err, strconv.Itoa(i), "name")
		}
		if err := checkPath(channels[i].Group, channels[i].Name); err != nil {
			return validate.PathedError(err, strconv.Itoa(i), "name")
		}
	}
	// A repeat fails here, so a clash of sibling names names one position.
	return validateRepeatedNames(siblings(channels))
}

// prepareCreate clears the key of each channel, which the Core assigns. A channel with
// a free key gets a new free key.
func prepareCreate(channels []Channel) {
	for i, ch := range channels {
		if ch.Free() {
			channels[i].RawKey = channel.FreeKey
		} else {
			channels[i].RawKey = 0
		}
	}
}

// resetStored resets each channel that exists in snap to its stored record. keys holds
// the key that the request gave each channel, or is nil when the request gave none. A
// channel whose key holds a stored channel of the same name resets to that channel. Of
// the others at one place, the first resets to the channel that holds its name there.
func (s *Service) resetStored(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []Channel,
	keys Keys,
) (set.Set[int], error) {
	reset := make(set.Set[int])
	places := siblings(channels)
	for i := range places {
		places[i].Name = normalizeName(places[i].Name)
	}
	keyed := lo.Filter(keys, func(k Key, _ int) bool { return k.Assigned() })
	if len(keyed) > 0 {
		var byKey []Channel
		if err := gorp.BindValues(s.table.NewRetrieve().
			Where(gorp.MatchKeys[Key, *Channel](keyed...)).
			SkipMissingKeys(), &byKey).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		keyPositions := positions(keys)
		for _, c := range byKey {
			for _, i := range keyPositions[c.Key()] {
				if c.Name == places[i].Name {
					channels[i] = c
					reset.Add(i)
				}
			}
		}
	}
	var existing []Channel
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(s.indexes.sibling.Filter(places...)), &existing).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	at := positions(places)
	for _, e := range existing {
		if i, ok := lo.Find(at[placeOf(e)], func(i int) bool {
			return !reset.Contains(i)
		}); ok {
			channels[i] = e
			reset.Add(i)
		}
	}
	return reset, nil
}

// allocateNew allocates keys for the channels without one through the
// distribution allocator, writes them, and returns their keys.
func (w Writer) allocateNew(
	ctx context.Context,
	channels []Channel,
	opts createOptions,
) (Keys, error) {
	newIndices := make([]int, 0, len(channels))
	for i, ch := range channels {
		if !ch.Key().Assigned() {
			newIndices = append(newIndices, i)
		}
	}
	return w.allocateAndWrite(ctx, channels, newIndices, opts)
}

func sameGroup(a, b *group.Key) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// attachCreates attaches a create action that holds the stored channel for each key,
// and gives each of channels the units that its stored channel has.
func (w Writer) attachCreates(
	ctx context.Context,
	channels []Channel,
	keys Keys,
) error {
	if len(keys) == 0 {
		return nil
	}
	var stored []Channel
	if err := gorp.BindValues(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](keys...)), &stored).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, c := range stored {
		w.dispatcher.Attach(w.tx, c.Key(), NewCreateAction(CreatePayload{Channel: c}))
	}
	// A heal can give a channel the units of the one that it replaces.
	byKey := lo.KeyBy(stored, Channel.Key)
	for i, c := range channels {
		if now, ok := byKey[c.Key()]; ok {
			channels[i].Units = now.Units
		}
	}
	return nil
}

// allocateAndWrite enforces the channel limit, allocates keys for the new channels,
// writes them to the table, and returns their keys. When the transaction commits, it
// records them in the external non-virtual set, and gives storage the keys of new
// channels of timestamps.
func (w Writer) allocateAndWrite(
	ctx context.Context,
	channels []Channel,
	newIndices []int,
	opts createOptions,
) (Keys, error) {
	if err := w.refuseTakenNames(ctx, channels, newIndices); err != nil {
		return nil, err
	}
	if err := w.checkLimit(channels, newIndices, opts); err != nil {
		return nil, err
	}
	free := lo.CountBy(newIndices, func(i int) bool { return channels[i].Free() })
	keys, err := w.allocate(ctx, len(newIndices)-free, false)
	if err != nil {
		return nil, err
	}
	freeKeys, err := w.allocate(ctx, free, true)
	if err != nil {
		return nil, err
	}
	toCreate := make([]Channel, len(newIndices))
	for j, i := range newIndices {
		if channels[i].Free() {
			channels[i].RawKey, freeKeys = freeKeys[0], freeKeys[1:]
		} else {
			channels[i].RawKey, keys = keys[0], keys[1:]
		}
		toCreate[j] = channels[i]
	}
	limited := lo.FilterMap(toCreate, func(ch Channel, _ int) (Key, bool) {
		return ch.Key(), opts.limited(ch)
	})
	if err := w.svc.table.NewCreate().
		Exclusive().
		Entries(new(lo.ToSlicePtr(toCreate))).
		Exec(ctx, w.tx); err != nil {
		// A request repeats no name in a folder (validateRepeatedNames), so a clash
		// sits at one position.
		return nil, nameTaken(err, siblings(channels))
	}
	w.recordCreated(limited, slices.ContainsFunc(toCreate, recordsClock))
	return KeysFromChannels(toCreate), nil
}

// allocate returns the keys of n new channels. When the transaction closes with no
// commit, as the one of a plan does, a later create gets the keys. A failed commit can
// leave a key in storage, so its keys stay used.
func (w Writer) allocate(ctx context.Context, n int, free bool) (Keys, error) {
	keys, err := w.svc.cfg.Channel.Allocate(ctx, n, free)
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	committing := false
	gorp.BeforeCommit(w.tx, func(context.Context) error {
		committing = true
		return nil
	})
	gorp.AfterEnd(w.tx, func(bool) {
		if !committing {
			w.svc.cfg.Channel.Release(keys)
		}
	})
	return keys, nil
}

// recordCreated counts keys toward the channel limit in each later create of the
// transaction, and keeps them in the external non-virtual set when it commits. When
// madeClock is true, it then gives storage the recorded clocks.
func (w Writer) recordCreated(keys Keys, madeClock bool) {
	w.svc.mu.Lock()
	created := &w.svc.mu.created
	if created.tx != w.tx {
		created.tx, created.count = w.tx, 0
	}
	created.count += len(keys)
	w.svc.mu.Unlock()
	var added bool
	gorp.BeforeCommit(w.tx, func(context.Context) error {
		w.svc.mu.Lock()
		w.svc.mu.externalNonVirtualSet.Insert(keys...)
		w.svc.mu.Unlock()
		added = true
		return nil
	})
	gorp.AfterEnd(w.tx, func(committed bool) {
		w.svc.mu.Lock()
		if created.tx == w.tx {
			created.tx, created.count = nil, 0
		}
		// With no commit, another transaction can have the released keys by now.
		if added && !committed {
			w.svc.mu.externalNonVirtualSet.Remove(keys...)
		}
		w.svc.mu.Unlock()
		if committed && madeClock {
			w.svc.syncRecordedClocks(context.Background())
		}
	})
}

// refuseTakenNames refuses a channel at newIndices in channels whose name a channel or
// a folder holds in its folder, before any key is allocated, so that the create uses no
// key. It returns the error that the sibling index returns at commit, which stays the
// rule for every write path.
func (w Writer) refuseTakenNames(
	ctx context.Context,
	channels []Channel,
	newIndices []int,
) error {
	for _, i := range newIndices {
		clash, found, err := w.svc.indexes.sibling.Taken(
			ctx, w.tx, placeOf(channels[i]),
		)
		if err != nil {
			return err
		}
		if found {
			return nameTaken(clash, siblings(channels))
		}
	}
	return nil
}

// checkLimit checks that the channels at newIndices in channels that the limit counts
// fit the channel limit. A create that adds none of them passes, so a Core over the
// limit still finds its stored channels.
func (w Writer) checkLimit(
	channels []Channel,
	newIndices []int,
	opts createOptions,
) error {
	externalNewCount := lo.CountBy(newIndices, func(i int) bool {
		return opts.limited(channels[i])
	})
	if externalNewCount == 0 || opts.replacesCounted {
		return nil
	}
	w.svc.mu.RLock()
	count := int(w.svc.mu.externalNonVirtualSet.Size())
	if w.svc.mu.created.tx == w.tx {
		count += w.svc.mu.created.count
	}
	w.svc.mu.RUnlock()
	return w.svc.cfg.Limit(types.Uint20(count + externalNewCount))
}

// validateRepeatedNames rejects a request that names one channel name twice in one
// folder.
func validateRepeatedNames(places []group.Sibling) error {
	seen := make(set.Set[group.Sibling], len(places))
	for i, s := range places {
		if seen.Contains(s) {
			return validate.PathedError(
				errors.Wrapf(
					validate.ErrValidation,
					"duplicate channel name '%s' in request",
					s.Name,
				),
				fmt.Sprintf("[%d].name", i),
			)
		}
		seen.Add(s)
	}
	return nil
}

// placeOf returns the place of c: its name in its folder, or with no folder at the top
// of its project, or of Global when it has no project.
func placeOf(c Channel) group.Sibling {
	s := group.Sibling{Name: c.Name}
	switch {
	case c.Group != nil:
		s.Parent = *c.Group
	case c.Project != nil:
		s.Project = *c.Project
	}
	return s
}

// siblings returns the place of each of channels.
func siblings(channels []Channel) []group.Sibling {
	out := make([]group.Sibling, len(channels))
	for i, ch := range channels {
		out[i] = placeOf(ch)
	}
	return out
}

// nameTaken returns err as a validation error at the request position of the channel
// whose name clashes when err is a clash of sibling names, and returns err unchanged
// otherwise. places holds the place of each channel of the request, at its position.
// errors.As finds the gorp.UniqueError of the clash in the error.
func nameTaken(err error, places []group.Sibling) error {
	var clash gorp.UniqueError
	if !errors.As(err, &clash) {
		return err
	}
	s, ok := clash.Value.(group.Sibling)
	if !ok {
		return err
	}
	i := slices.Index(places, s)
	if i < 0 {
		return err
	}
	return validate.PathedError(group.SiblingError(err), strconv.Itoa(i))
}

func (w Writer) delete(
	ctx context.Context,
	keys Keys,
	planned *gorp.DeleteEffects,
) error {
	if err := w.svc.CheckOwedTimes(keys...); err != nil {
		return err
	}
	claimed, droppedClock, err := w.deleteRecords(ctx, keys, planned)
	if err != nil {
		return err
	}
	if err := w.clearLimitStatus(ctx); err != nil {
		return err
	}
	pending := PendingDrop{Key: uuid.New(), Keys: claimed}
	var release func()
	if len(claimed) > 0 {
		if err := w.svc.pendingDrops.NewCreate().
			Entry(&pending).
			Exec(ctx, w.tx); err != nil {
			return err
		}
		// The commit claims the stored and leased virtual channels, so a refused delete
		// holds nothing.
		gorp.BeforeCommit(w.tx, func(context.Context) error {
			var err error
			release, err = w.svc.cfg.Framer.ClaimDelete(claimed)
			return err
		})
	}
	gorp.AfterEnd(w.tx, func(committed bool) {
		if !committed {
			if release != nil {
				release()
			}
			return
		}
		w.svc.mu.Lock()
		w.svc.mu.externalNonVirtualSet.Remove(keys...)
		w.svc.mu.Unlock()
		if droppedClock {
			w.svc.syncRecordedClocks(context.Background())
		}
		if release != nil {
			// A hook must not commit, so the storage delete runs on the drops worker.
			w.svc.drops.push(pending, release)
		}
	})
	return nil
}

// deleteRecords deletes the records of keys. It returns the keys that are not free,
// whose storage the delete must claim, and whether one of the channels records a clock.
func (w Writer) deleteRecords(
	ctx context.Context,
	keys Keys,
	planned *gorp.DeleteEffects,
) (claimed Keys, droppedClock bool, err error) {
	del := w.svc.table.NewDelete().Held(w.svc.tombstones.held)
	if planned != nil {
		del = del.Planned(*planned)
	}
	if err = del.
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		Guard(func(_ gorp.Context, c *Channel) error {
			if !c.Key().Free() {
				claimed = append(claimed, c.Key())
			}
			droppedClock = droppedClock || recordsClock(*c)
			return nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, false, err
	}
	return claimed, droppedClock, nil
}

// checkRename returns a validation error when c cannot take the name next. It checks
// only the name, so a rename keeps each other field that a newer rule refuses. A stored
// name that the rule refuses stays writable while a rename keeps it, in any normal
// form.
func (s *Service) checkRename(c Channel, next string, allowBuiltin bool) error {
	if !allowBuiltin && s.IsBuiltin(c.Key()) {
		return validate.Errorf("can't rename built-in channel %q", c.Name)
	}
	v := validate.New()
	if v.NotEmptyString("name", next) {
		return v.Error()
	}
	if next == normalizeName(c.Name) {
		return nil
	}
	return validate.PathedError(checkSegment(next), "name")
}

// CheckRename returns the error that Writer.Rename of the channel key to name returns
// for a built-in channel, a name that breaks the name rule, or a name that a channel or
// a folder beside the channel holds, as seen by snap. It returns nil for a name whose
// holder allowed refuses, so that its answer names no record that the caller cannot
// see. A nil allowed accepts each record.
func (s *Service) CheckRename(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
	name string,
	allowed func(resource.ID) (bool, error),
) error {
	var c Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&c).
		Exec(ctx, snap); err != nil {
		return err
	}
	name = normalizeName(name)
	if err := s.checkRename(c, name, false); err != nil {
		return validate.PathedError(err, "0")
	}
	if name == normalizeName(c.Name) {
		return nil
	}
	c.Name = name
	return clashError(s.cfg.Group.CheckArrivals(
		ctx, snap, []group.Arrival{arrivalOf(c)}, nil, allowed,
	))
}

// positions maps each value in vals to the positions that hold it, in ascending order.
func positions[T comparable](vals []T) map[T][]int {
	pos := make(map[T][]int, len(vals))
	for i, v := range vals {
		pos[v] = append(pos[v], i)
	}
	return pos
}
