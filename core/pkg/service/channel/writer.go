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
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, deletes, and edits channels within a single transaction. A create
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
	retrieveIfExists bool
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

// RetrieveIfExists returns a CreateOption that, when a channel with the same handle in
// the same folder already exists, populates the provided channel from the existing
// record instead of returning an error. A channel with no group matches a channel at
// the top of its project, or at the top of Global when it names none. A provided
// channel whose key holds a stored channel of the same handle takes that channel, in
// any folder.
func RetrieveIfExists() CreateOption {
	return func(o *createOptions) { o.retrieveIfExists = true }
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
// transaction of w, with any actions it computes, which it returns. A new name also
// changes the handle that follows it, as Service.Place says. A change of the handle
// writes only the channel record. A move into a group also moves the channel into the
// project of the group, or out of its project when the group is global, whatever
// project acts name. A move into another project moves it out of its group. Apply
// returns an error wrapping validate.ErrValidation for an invalid action or result, and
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
	next, computed, err := w.svc.Place(ctx, w.tx, prev, next, acts...)
	if err != nil {
		return nil, err
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}
	if err = validateText(next); err != nil {
		return nil, err
	}
	if next.Handle != prev.Handle {
		if err = w.svc.checkHandle(prev, next.Handle, false); err != nil {
			return nil, validate.PathedError(err, "0")
		}
	}
	if next.Handle != prev.Handle || !sameGroup(prev.Group, next.Group) {
		if err = checkPath(next.Group, next.Handle); err != nil {
			return nil, validate.PathedError(err, "0", "handle")
		}
	}
	// One write of the handle and the place checks the handle at the new place.
	if err = w.svc.table.NewCreate().Entry(&next).Exec(ctx, w.tx); err != nil {
		return nil, handleTaken(err, siblings([]Channel{next}))
	}
	if next.Unit != prev.Unit && !w.deploy {
		w.claimUnit(next)
	}
	if typed && !setsField(acts, "data_type") {
		computed = append(computed, dataTypeAction(next.DataType))
	}
	if slices.ContainsFunc(acts, func(a Action) bool { return a.SetUnit != nil }) {
		// A client takes the text of the unit from the units, so they go first.
		computed = append(computed,
			NewSetAction(SetPayload{Path: []string{"units"}, Value: next.Units}),
			NewSetAction(SetPayload{Path: []string{"unit_key"}, Value: next.Unit}),
		)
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
			prev.Handle,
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
			c.Handle,
		)
	case telem.CodeOf(dt) == telem.DataTypeCodeUnknown:
		err = errors.Wrapf(validate.ErrValidation, "unknown data type %q", dt)
	}
	return validate.PathedError(err, "data_type")
}

// setsField reports whether acts hold a set of field.
func setsField(acts []Action, field string) bool {
	return slices.ContainsFunc(acts, func(a Action) bool {
		return a.Set != nil && slices.Equal(a.Set.Path, []string{field})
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

// Place returns next, the edit of the channel prev by acts, with the group, the
// project, and the handle that Writer.Apply stores for it, and the actions that this
// adds to the edit, as seen by snap. A group and a project that disagree settle as
// project.Place says. A handle that the name of prev gives, in any case, follows a new
// name, and so does any handle when prev has no name. It stays when acts set the
// handle, when the new name gives none, or when another record has the new one. Place
// returns an error wrapping validate.ErrValidation for a move of a built-in channel,
// and for a group that does not exist or cannot hold a channel.
func (s *Service) Place(
	ctx context.Context,
	snap gorp.Snapshot,
	prev, next Channel,
	acts ...Action,
) (Channel, []Action, error) {
	moved := !sameGroup(prev.Group, next.Group) ||
		lo.FromPtr(prev.Project) != lo.FromPtr(next.Project)
	if moved && s.IsBuiltin(prev.Key()) {
		return Channel{}, nil, errors.Wrapf(
			validate.ErrValidation,
			"can't move built-in channel %q",
			prev.Handle,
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
	followed, err := s.follow(ctx, snap, prev, next, acts, nil)
	if err != nil {
		return Channel{}, nil, err
	}
	if followed != nil && !followed.Stays {
		next.Handle = followed.Handle
		added = append(added, NewSetAction(
			SetPayload{Path: []string{"handle"}, Value: next.Handle},
		))
	}
	return next, added, nil
}

// FollowedHandle is what a new name does to the handle of a channel that follows it.
type FollowedHandle struct {
	// Handle is the handle that the new name gives.
	Handle handle.Text
	// Stays is true when the channel keeps its handle, because it cannot take the new
	// one.
	Stays bool
	// Holder is the record that has the new handle. Nil when the handle follows, when
	// no channel can have the new one there, and when the caller cannot retrieve the
	// record.
	Holder *resource.ID
}

// follow returns what the change of prev to next by acts does to a handle that follows
// the name, as Place says, or nil when the handle does not follow. It names the holder
// of a taken handle only when allowed accepts it. A nil allowed accepts each record.
func (s *Service) follow(
	ctx context.Context,
	snap gorp.Snapshot,
	prev, next Channel,
	acts []Action,
	allowed func(resource.ID) (bool, error),
) (*FollowedHandle, error) {
	if next.Name == prev.Name || s.IsBuiltin(prev.Key()) || setsField(acts, "handle") ||
		(prev.Name != "" &&
			handle.Fold(prev.Handle) != handle.From(prev.Name, "")) {
		return nil, nil
	}
	h := handle.From(next.Name, "")
	if h == "" || h == handle.Fold(prev.Handle) {
		return nil, nil
	}
	f := &FollowedHandle{Handle: h, Stays: checkPath(next.Group, h) != nil}
	if f.Stays {
		return f, nil
	}
	next.Handle = h
	err := s.cfg.Group.CheckArrivals(
		ctx, snap, []group.Arrival{arrivalOf(next)}, nil, nil,
	)
	clash, taken := errors.AsType[gorp.UniqueError](err)
	if !taken {
		return f, err
	}
	f.Stays = true
	holder := resource.ID{
		Type: resource.Type(clash.Holder.Table), Key: clash.Holder.Key,
	}
	if allowed != nil {
		if ok, err := allowed(holder); err != nil || !ok {
			return f, err
		}
	}
	f.Holder = &holder
	return f, nil
}

// Follow returns the channel key after an apply of acts, as seen by snap, and what a
// new name in acts does to its handle, or nil when the handle does not follow it, as
// Place says. It names the holder of a taken handle only when allowed accepts it. A nil
// allowed accepts each record.
func (s *Service) Follow(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
	allowed func(resource.ID) (bool, error),
	acts ...Action,
) (Channel, *FollowedHandle, error) {
	var prev Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&prev).
		Exec(ctx, snap); err != nil {
		return Channel{}, nil, err
	}
	next, err := Reduce(prev, acts...)
	if err != nil {
		return Channel{}, nil, err
	}
	f, err := s.follow(ctx, snap, prev, next, acts, allowed)
	if err != nil {
		return Channel{}, nil, err
	}
	if f != nil && !f.Stays {
		next.Handle = f.Handle
	}
	return next, f, nil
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
// in a group takes the project of the group, and fails when it names another project. A
// channel with a name and no handle takes the handle that its name gives, such as
// tank_pressure for "Tank Pressure". A taken handle fails, also one from a name, since
// a second channel with a number would split the data of a script that runs twice. The
// error of a failed channel is a validate.PathError whose path starts with the position
// of the channel in channels.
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

// DeleteManyByHandles deletes the top-level channels with the given handles. Unless
// allowBuiltin is true, deleting any built-in channel returns an error and no channels
// are deleted. When a writer holds one of the channels, the commit of the transaction
// fails with an error that wraps cesium.ErrOpen.
func (w Writer) DeleteManyByHandles(
	ctx context.Context, handles []Handle, allowBuiltin bool,
) error {
	places := make([]group.Sibling, len(handles))
	for i, h := range handles {
		places[i].Name = h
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
				c.Handle,
			)
		}
	}
	return nil
}

// ChangeHandle gives the channel with the given key the handle next, and attaches a set
// of the handle. Unless allowBuiltin is true, a built-in channel returns an error. It
// checks only the new handle, so it also changes a stored channel that a newer rule
// refuses, such as one with no data type.
func (w Writer) ChangeHandle(
	ctx context.Context, key Key, next Handle, allowBuiltin bool,
) error {
	var place group.Sibling
	if err := w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Channel](key)).
		ChangeErr(func(_ gorp.Context, c *Channel) (*Channel, error) {
			if err := w.svc.checkHandle(*c, next, allowBuiltin); err != nil {
				return nil, validate.PathedError(err, "0")
			}
			if next != c.Handle {
				if err := checkPath(c.Group, next); err != nil {
					return nil, validate.PathedError(err, "0", "handle")
				}
			}
			c.Handle = next
			place = placeOf(*c)
			return c, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return handleTaken(err, []group.Sibling{place})
	}
	w.dispatcher.Attach(w.tx, key, NewSetAction(
		SetPayload{Path: []string{"handle"}, Value: next},
	))
	return nil
}

// create orchestrates channel creation: it fills and checks handles, resolves existing
// channels, allocates keys through the distribution allocator, and writes the rich
// channel records to the table.
func (w Writer) create(
	ctx context.Context,
	channels []Channel,
	opts createOptions,
) error {
	if err := w.validateCreate(ctx, channels); err != nil {
		return err
	}
	var keys Keys
	if opts.retrieveIfExists && slices.ContainsFunc(channels, func(c Channel) bool {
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
	if opts.retrieveIfExists {
		if stored, err = w.svc.resetStored(ctx, w.tx, channels, keys); err != nil {
			return err
		}
	}
	if err := checkCreatedHandles(channels, stored); err != nil {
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

// validateText returns a validation error when the name or the description of ch is not
// valid UTF-8, which has no length in characters.
func validateText(ch Channel) error {
	if !utf8.ValidString(ch.Name) {
		return validate.PathedError(validate.Errorf("must be valid UTF-8"), "name")
	}
	if !utf8.ValidString(ch.Description) {
		return validate.PathedError(
			validate.Errorf("must be valid UTF-8"),
			"description",
		)
	}
	return nil
}

// takeHandle gives ch, a new channel with a name and no handle, the handle that its
// name gives. It adds no number to a taken handle, as other records do: a second
// channel would split the data of a test. It returns a validation error when ch has
// neither, or when the name holds no letter or digit of a handle.
func takeHandle(ch *Channel) error {
	if ch.Handle != "" {
		return nil
	}
	if ch.Name == "" {
		return validate.PathedError(validate.Errorf("required"), "handle")
	}
	if ch.Handle = handle.From(ch.Name, ""); ch.Handle != "" {
		return nil
	}
	return validate.PathedError(validate.Errorf(
		"the name %q has no letter or digit that a handle can hold, so give the "+
			"channel a handle",
		ch.Name,
	), "handle")
}

// validateCreate gives each channel its handle, validates it and its group, and gives a
// channel in a group the project of the group. checkCreatedHandles checks the paths
// once the create knows which channels exist.
func (w Writer) validateCreate(ctx context.Context, channels []Channel) error {
	projects := make(map[group.Key]*project.Key)
	for i := range channels {
		if err := takeHandle(&channels[i]); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
		if err := channels[i].Validate(); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
		if err := validateText(channels[i]); err != nil {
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

// checkCreatedHandles checks that each channel that the create writes can take its
// path. A channel at a position in stored keeps the handle of its stored record. The
// sibling index refuses a handle that another channel or a folder holds in its folder
// when the create writes.
func checkCreatedHandles(channels []Channel, stored set.Set[int]) error {
	for i := range channels {
		if stored.Contains(i) {
			continue
		}
		if err := errors.Combine(
			handle.Check(channels[i].Handle),
			checkPath(channels[i].Group, channels[i].Handle),
		); err != nil {
			return validate.PathedError(err, strconv.Itoa(i), "handle")
		}
	}
	// A repeat fails here, so a clash of sibling handles names one position.
	return validateRepeatedHandles(siblings(channels))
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
// channel whose key holds a stored channel of the same handle resets to that channel.
// Of the others at one place, the first resets to the channel that holds its handle
// there.
func (s *Service) resetStored(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []Channel,
	keys Keys,
) (set.Set[int], error) {
	reset := make(set.Set[int])
	places := siblings(channels)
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
				if handle.Fold(c.Handle) == handle.Fold(places[i].Name) {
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
	at := positions(lo.Map(places, func(s group.Sibling, _ int) group.Sibling {
		return s.FoldHandle()
	}))
	for _, e := range existing {
		if i, ok := lo.Find(at[foldedPlace(e)], func(i int) bool {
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
	if err := w.refuseTakenHandles(ctx, channels, newIndices); err != nil {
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
		// A request repeats no handle in a folder (validateRepeatedHandles), so a clash
		// sits at one position.
		return nil, handleTaken(err, siblings(channels))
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

// refuseTakenHandles refuses a channel at newIndices in channels whose handle a channel
// or a folder holds in its folder, before any key is allocated, so that the create uses
// no key. It returns the error that the sibling index returns at commit, which stays
// the rule for every write path.
func (w Writer) refuseTakenHandles(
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
			return handleTaken(clash, siblings(channels))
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

// validateRepeatedHandles rejects a request that holds one channel handle twice in one
// folder.
func validateRepeatedHandles(places []group.Sibling) error {
	seen := make(set.Set[group.Sibling], len(places))
	for i, s := range places {
		at := s.FoldHandle()
		if seen.Contains(at) {
			return validate.PathedError(
				errors.Wrapf(
					validate.ErrValidation,
					"duplicate channel handle %s in request",
					s.Name,
				),
				fmt.Sprintf("[%d].handle", i),
			)
		}
		seen.Add(at)
	}
	return nil
}

// placeOf returns the place of c: its handle in its folder, or with no folder at the
// top of its project, or of Global when it has no project.
func placeOf(c Channel) group.Sibling {
	s := group.Sibling{Name: c.Handle}
	switch {
	case c.Group != nil:
		s.Parent = *c.Group
	case c.Project != nil:
		s.Project = *c.Project
	}
	return s
}

// foldedPlace returns the place of c with its handle in the form of handle.Fold, so two
// places that are one compare equal.
func foldedPlace(c Channel) group.Sibling { return placeOf(c).FoldHandle() }

// siblings returns the place of each of channels.
func siblings(channels []Channel) []group.Sibling {
	out := make([]group.Sibling, len(channels))
	for i, ch := range channels {
		out[i] = placeOf(ch)
	}
	return out
}

// handleTaken returns err as a validation error at the request position of the channel
// whose handle clashes when err is a clash of sibling handles, and returns err
// unchanged otherwise. places holds the place of each channel of the request, at its
// position. errors.As finds the gorp.UniqueError of the clash in the error.
func handleTaken(err error, places []group.Sibling) error {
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

// checkHandle returns a validation error when c cannot take the handle next. It checks
// only the handle, so a change of it keeps each other field that a newer rule refuses.
func (s *Service) checkHandle(c Channel, next Handle, allowBuiltin bool) error {
	if !allowBuiltin && s.IsBuiltin(c.Key()) {
		return validate.PathedError(validate.Errorf(
			"cannot change the handle of built-in channel %s", c.Handle,
		), "handle")
	}
	if next == c.Handle {
		return nil
	}
	if err := handle.CheckChange(c.Handle, next); err != nil {
		return validate.PathedError(err, "handle")
	}
	return Channel{Handle: next, DataType: telem.Float64T}.Validate()
}

// CheckHandle returns the error that Writer.ChangeHandle of the channel key to next
// returns for a built-in channel, a handle that breaks the format, or a handle that a
// channel or a folder beside the channel holds, as seen by snap. It returns nil for a
// handle whose holder allowed refuses, so that its answer names no record that the
// caller cannot see. A nil allowed accepts each record.
func (s *Service) CheckHandle(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
	next Handle,
	allowed func(resource.ID) (bool, error),
) error {
	var c Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&c).
		Exec(ctx, snap); err != nil {
		return err
	}
	if err := s.checkHandle(c, next, false); err != nil {
		return validate.PathedError(err, "0")
	}
	if next == c.Handle {
		return nil
	}
	c.Handle = next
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
