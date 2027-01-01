// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Task]
	named      group.NamedTable[Key, *Task]
	handled    group.HandledTable[Key, *Task]
	configs    config.Registry
	dispatcher actions.Dispatcher[Key, Action]
	racks      rack.Writer
	guardRack  gorp.GuardFunc[rack.Key, *rack.Rack]
	rackOf     func(context.Context, gorp.Tx, gorp.Target) (rack.Key, bool, error)
	channels   *channel.Service
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Read pressures (1)", to a task whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// check returns a validation error when t is not valid. The schema cannot give the name
// the type resource.Name, because Oracle allows no pattern on a generic struct, so
// check applies the rule of that type.
func check(t Task) error {
	if err := t.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(t.Name) != t.Name {
		return validate.PathedError(errors.Wrap(
			validate.ErrValidation,
			"Name must contain text and must not start or end with a space",
		), "name")
	}
	return nil
}

// notDeployedMessage is the message of the status of a task with no live instance.
const notDeployedMessage = "Task not deployed"

// resolveStatus returns the status to persist for t. Without a provided status, a new
// task has no live instance, so it gets a quiet "not deployed" placeholder. The owner
// selects the status, so a provided key is ignored.
func resolveStatus(t *Task, provided *Status) *Status {
	if provided == nil {
		return &Status{
			Owner:   new(t.ResourceID()),
			Time:    telem.Now(),
			Name:    t.Name,
			Message: notDeployedMessage,
			Variant: status.VariantDisabled,
		}
	}
	provided.Key = ""
	provided.Owner = new(t.ResourceID())
	provided.Name = t.Name
	return provided
}

// Create creates a task. The task's config is stored as a record keyed by the task's
// key in its type's config store; the task row itself carries only the config hash.
// Create puts the task on the rack of the devices that its config uses. It returns an
// error wrapping validate.ErrValidation when a task with the key exists, when another
// task holds the name in its project or in Global, when its channel folder belongs to
// another project, or when those devices sit on more than one rack. Internal tasks and
// the tasks of Arcs can share a name. A provided status is persisted as given. Without
// one, the task gets a "not deployed" placeholder. A config that cannot start replaces
// either with an error status. Create clears the tares of t, because only Tare stores
// them. After the transaction commits, Create broadcasts a create action that carries
// the stored task.
func (w Writer) Create(ctx context.Context, t *Task) error {
	if t.Key == uuid.Nil() {
		t.Key = uuid.New()
	}
	t.Tares = nil
	if err := check(*t); err != nil {
		return err
	}
	if _, err := ChannelProject(ctx, w.tx, *t); err != nil {
		return err
	}
	store, ok := w.configs.Store(t.Type)
	if !ok {
		return errors.Wrapf(validate.ErrValidation, "unknown task type %q", t.Type)
	}
	if err := w.handled.Take(ctx, w.tx, t, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.TakeFreeName(ctx, w.tx, t); err != nil {
		return err
	}
	record, err := store.Prepare(ctx, w.tx, t.Key, t.Name, t.Config)
	if err != nil {
		return configError(err)
	}
	if t.Config, err = record.Data(); err != nil {
		return err
	}
	t.ConfigHash = record.Hash()
	providedStatus := t.Status
	if err = w.createRow(ctx, t); err != nil {
		return err
	}
	if err = record.Write(ctx, w.tx); err != nil {
		return configError(err)
	}
	placed := t.Rack
	if err := w.place(ctx, t); err != nil {
		return err
	}
	// The hash also covers the records that the config references, which the write of
	// the record can create.
	rewritten, err := w.storeHash(ctx, store, t)
	if err != nil {
		return err
	}
	if !rewritten && !sameKey(t.Rack, placed) {
		if err := w.writeRow(ctx, *t); err != nil {
			return err
		}
	}
	t.Status = resolveStatus(t, providedStatus)
	if err := w.status.Set(ctx, t.Status); err != nil {
		return err
	}
	reported, err := w.reportFit(ctx, *t, store)
	if err != nil {
		return err
	}
	if reported != nil {
		t.Status = reported
	}
	w.dispatcher.Attach(
		w.tx,
		t.Key,
		NewCreateAction(CreatePayload{Task: *t}),
	)
	return nil
}

// createRow writes the row of t, which holds no config or status, and clears t.Status.
func (w Writer) createRow(ctx context.Context, t *Task) error {
	cfg := t.Config
	t.Config, t.Status = nil, nil
	err := w.named.Create(ctx, w.tx, t)
	t.Config = cfg
	return err
}

// CreateMany creates the given tasks. It returns an error wrapping
// validate.ErrValidation when a task with one of their keys exists.
func (w Writer) CreateMany(ctx context.Context, tasks *[]Task) error {
	for i := range *tasks {
		if err := w.Create(ctx, &(*tasks)[i]); err != nil {
			return err
		}
	}
	return nil
}

// renameStatus gives name to the status of the task with id. The status API can delete
// the status of a task that still exists, so a missing one is no error.
func renameStatus(
	ctx context.Context,
	statuses status.Writer,
	id resource.ID,
	name string,
) error {
	return errors.Skip(statuses.RenameOwned(ctx, id, name), query.ErrNotFound)
}

// Apply applies the actions to the task with the given key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w, then a
// set of the stored config when storing changed it, such as by filling a default, then
// a set of the new config hash, then a set of the rack when the edited config moves the
// task to the rack of its devices, then a remove of the channel folder when the task
// moves to a project that cannot use it, then a set of the handle when it follows a new
// name. Apply returns the actions it added. Apply returns an error wrapping
// validate.ErrValidation when an action is a create, the result fails to decode or
// validate, or the devices of the config sit on more than one rack, and an error
// wrapping query.ErrNotFound when no task has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	added, err := w.apply(ctx, key, acts)
	if err != nil {
		return nil, err
	}
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, added)...)
	return added, nil
}

// apply applies the actions to the task with the given key and stores the result. It
// returns the actions that only the Core computes for an edit of the config: a set of
// the stored config when storing changed it, such as by filling a default, then a set
// of the new config hash, then a set of the rack when the task moves to another one,
// then a remove of the channel folder when the new project of the task cannot use it,
// then a set of the handle when it follows a new name.
func (w Writer) apply(ctx context.Context, key Key, acts []Action) ([]Action, error) {
	var prev Task
	if err := gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Task](key)), &prev).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	others, cursors, err := splitConfig(acts)
	if err != nil {
		return nil, err
	}
	next, err := Reduce(prev, others...)
	if err != nil {
		return nil, err
	}
	followed, err := w.handled.Follow(ctx, w.tx, &prev, &next)
	if err != nil {
		return nil, err
	}
	if err := check(next); err != nil {
		return nil, err
	}
	added, err := w.settleChannelGroup(ctx, prev, &next)
	if err != nil {
		return nil, err
	}
	if len(cursors) > 0 {
		moved := !sameKey(prev.Project, next.Project)
		computed, err := w.applyConfig(ctx, &next, cursors, moved)
		if err != nil {
			return nil, err
		}
		added = slices.Concat(computed, added)
	}
	if err := w.table.NewCreate().Entry(&next).Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	if followed != "" {
		added = append(added, NewSetAction(
			SetPayload{Path: []string{"handle"}, Value: followed},
		))
	}
	if next.Name != prev.Name {
		if err := renameStatus(ctx, w.status, ResourceID(key), next.Name); err != nil {
			return nil, err
		}
	}
	return added, nil
}

// applyConfig applies the cursors to the config of t, and moves t to the rack of the
// devices of the new config. moved is true when t has a new project that is not stored
// yet. It returns the actions of editConfig, then a set of the rack when t moves to
// another one.
func (w Writer) applyConfig(
	ctx context.Context,
	t *Task,
	cursors []patch.Cursor,
	moved bool,
) ([]Action, error) {
	// The links of the config are checked against the project of the stored task, so a
	// new project is stored first.
	if moved {
		if err := w.writeRow(ctx, *t); err != nil {
			return nil, group.SiblingError(err)
		}
	}
	computed, err := w.editConfig(ctx, t, cursors)
	if err != nil {
		return nil, err
	}
	placed := t.Rack
	if err = w.place(ctx, t); err != nil {
		return nil, err
	}
	if !sameKey(t.Rack, placed) {
		computed = append(computed, NewSetAction(SetPayload{
			Path:  []string{"rack"},
			Value: t.Rack,
		}))
	}
	return computed, nil
}

// splitConfig returns the actions that do not edit the task's config, then the cursors
// of the actions that do, each past the segment that names the config.
func splitConfig(acts []Action) ([]Action, []patch.Cursor, error) {
	var (
		others  []Action
		cursors []patch.Cursor
	)
	for _, a := range acts {
		c, ok, err := a.cursor()
		if err != nil {
			return nil, nil, err
		}
		if ok && c.Segment() == "config" {
			cursors = append(cursors, c.Next())
		} else {
			others = append(others, a)
		}
	}
	return others, cursors, nil
}

// editConfig applies the cursors to the config of t, stores it, and sets the config
// hash of t. It returns a set of the stored config when storing changed it, then a set
// of the hash.
func (w Writer) editConfig(
	ctx context.Context,
	t *Task,
	cursors []patch.Cursor,
) ([]Action, error) {
	store, ok := w.configs.Store(t.Type)
	if !ok {
		return nil, errors.Wrapf(validate.ErrValidation, "unknown task type %q", t.Type)
	}
	rec, changed, err := store.Edit(ctx, w.tx, t.Key, t.Name, cursors)
	if err != nil {
		return nil, configError(err)
	}
	if err = rec.Write(ctx, w.tx); err != nil {
		return nil, configError(err)
	}
	if t.ConfigHash, err = w.hashConfig(ctx, store, *t); err != nil {
		return nil, err
	}
	if _, err = w.reportFit(ctx, *t, store); err != nil {
		return nil, err
	}
	var computed []Action
	if changed {
		stored, err := rec.Data()
		if err != nil {
			return nil, err
		}
		computed = append(computed, NewSetAction(SetPayload{
			Path:  []string{"config"},
			Value: stored,
		}))
	}
	return append(computed, NewSetAction(SetPayload{
		Path:  []string{"config_hash"},
		Value: t.ConfigHash,
	})), nil
}

// configError roots a path error of a config store, whose path starts inside the
// config, at the config of the task. It returns any other error as it is.
func configError(err error) error {
	if _, ok := errors.AsType[validate.PathError](err); ok {
		return validate.PathedError(err, "config")
	}
	return err
}

// Tare stores each of tares on the task with the given key, in place of the tare that
// its channel had, and removes the tares of the channels in cleared. When that changes
// the tares of the task, the commit broadcasts a set of them. Tare returns an error
// wrapping validate.ErrValidation when an offset is not finite or no channel has the
// key of a tare, and an error wrapping query.ErrNotFound when no task has the key.
func (w Writer) Tare(
	ctx context.Context,
	key Key,
	tares []Tare,
	cleared channel.Keys,
) error {
	var t Task
	if err := gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Task](key)), &t).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	next := slices.DeleteFunc(slices.Clone(t.Tares), func(tare Tare) bool {
		return slices.Contains(cleared, tare.Channel)
	})
	for _, tare := range tares {
		i := slices.IndexFunc(
			next,
			func(o Tare) bool { return o.Channel == tare.Channel },
		)
		if i < 0 {
			next = append(next, tare)
		} else {
			next[i] = tare
		}
	}
	if slices.Equal(next, t.Tares) {
		return nil
	}
	t.Tares = next
	if err := t.Validate(); err != nil {
		return err
	}
	if err := w.writeRow(ctx, t); err != nil {
		return err
	}
	w.dispatcher.Attach(
		w.tx,
		key,
		NewSetAction(SetPayload{Path: []string{"tares"}, Value: t.Tares}),
	)
	return nil
}

// syncConfig stores the hash of the config stored for the task with the given key, and
// attaches a set of the stored config, then a set of the hash. It then reports on the
// status of the task whether the config still fits.
func (w Writer) syncConfig(ctx context.Context, key Key) error {
	var t Task
	if err := gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Task](key)), &t).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	store, ok := w.configs.Store(t.Type)
	if !ok {
		return errors.Wrapf(validate.ErrValidation, "unknown task type %q", t.Type)
	}
	stored, err := store.Read(ctx, w.tx, key)
	if err != nil {
		return err
	}
	if t.ConfigHash, err = w.hashConfig(ctx, store, t); err != nil {
		return err
	}
	if err := w.table.NewCreate().Entry(&t).Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(
		w.tx,
		key,
		NewSetAction(SetPayload{Path: []string{"config"}, Value: stored}),
		NewSetAction(SetPayload{Path: []string{"config_hash"}, Value: t.ConfigHash}),
	)
	_, err = w.reportFit(ctx, t, store)
	return err
}

// targetSet runs when a record that the config of the task with the given key
// references is written. It removes from the config each part that references a part
// that the record no longer holds, stores the hash of the config, and attaches a set of
// each that changed. It then reports on the status of the task whether the config still
// fits. It returns whether it removed a part of the config.
func (w Writer) targetSet(ctx context.Context, key Key) (bool, error) {
	t, store, err := w.withStore(ctx, key)
	if err != nil {
		return false, err
	}
	detached, err := store.Detach(ctx, w.tx, key)
	if err != nil {
		return false, err
	}
	rehashed, err := w.storeHash(ctx, store, &t)
	if err != nil {
		return false, err
	}
	var acts []Action
	if detached {
		stored, err := store.Read(ctx, w.tx, key)
		if err != nil {
			return false, err
		}
		acts = append(
			acts,
			NewSetAction(SetPayload{Path: []string{"config"}, Value: stored}),
		)
	}
	if rehashed {
		acts = append(acts, NewSetAction(SetPayload{
			Path:  []string{"config_hash"},
			Value: t.ConfigHash,
		}))
	}
	if len(acts) > 0 {
		w.dispatcher.Attach(w.tx, key, acts...)
	}
	_, err = w.reportFit(ctx, t, store)
	return detached, err
}

// unfitMessage is the message of the status that reportFit sets on a task whose config
// does not fit a record that it references.
const unfitMessage = "Task cannot start"

// storedStatus returns the status of t, or the zero status when t has none.
func (w Writer) storedStatus(ctx context.Context, t Task) (Status, error) {
	joined, err := w.statuses.Join[StatusDetails](
		ctx,
		w.tx,
		[]resource.ID{t.ResourceID()},
	)
	if err != nil || joined[0] == nil {
		return Status{}, err
	}
	return *joined[0], nil
}

// reportFit sets an error status on t when its config does not fit a record that it
// references, and replaces that status once the config fits again. Either status keeps
// the details of the deployed instance. reportFit returns the status it set, or nil
// when it left the status of t as it was.
func (w Writer) reportFit(
	ctx context.Context,
	t Task,
	store config.Store,
) (*Status, error) {
	unfit := store.Check(ctx, w.tx, t.Key)
	if unfit != nil && !errors.Is(unfit, validate.ErrValidation) {
		return nil, unfit
	}
	prev, err := w.storedStatus(ctx, t)
	if err != nil {
		return nil, err
	}
	deployed := prev.Details.ConfigHash != ""
	next := Status{
		Key:     prev.Key,
		Owner:   new(t.ResourceID()),
		Time:    telem.Now(),
		Name:    t.Name,
		Details: prev.Details,
	}
	switch {
	case unfit != nil:
		next.Variant = status.VariantError
		next.Message = unfitMessage
		next.Description = unfitDescription(unfit, prev.Details.Running)
		if prev.Variant == next.Variant && prev.Message == next.Message &&
			prev.Description == next.Description {
			return nil, nil
		}
	case prev.Message != unfitMessage:
		return nil, nil
	case !deployed:
		next.Variant = status.VariantDisabled
		next.Message = notDeployedMessage
	case prev.Details.Running:
		next.Variant = status.VariantSuccess
		next.Message = "Task running"
		if prev.Details.ConfigHash != t.ConfigHash {
			next.Description = "The task still runs its last deployed config. " +
				"Deploy the task to run the new one."
		}
	default:
		next.Variant = status.VariantInfo
		next.Message = "Task can start"
		if prev.Details.ConfigHash != t.ConfigHash {
			next.Description = "Deploy the task to run the new config."
		}
	}
	if err := w.status.Set(ctx, &next); err != nil {
		return nil, err
	}
	return &next, nil
}

// unfitDescription returns the description of the error status of a task whose config
// does not fit, for the validation error unfit. running says whether the task still
// runs.
func unfitDescription(unfit error, running bool) string {
	if running {
		return "The task still runs its last deployed config. " + Describe(unfit)
	}
	return Describe(unfit)
}

// withStore returns the task with the given key and the config store of its type.
func (w Writer) withStore(ctx context.Context, key Key) (Task, config.Store, error) {
	var t Task
	if err := gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Task](key)), &t).
		Exec(ctx, w.tx); err != nil {
		return Task{}, nil, err
	}
	store, ok := w.configs.Store(t.Type)
	if !ok {
		return Task{}, nil, errors.Wrapf(
			validate.ErrValidation,
			"unknown task type %q",
			t.Type,
		)
	}
	return t, store, nil
}

// storeHash sets the config hash of t to the hash of its stored config and writes the
// task row when the hash changed. It reports whether it changed.
func (w Writer) storeHash(
	ctx context.Context,
	store config.Store,
	t *Task,
) (bool, error) {
	hash, err := w.hashConfig(ctx, store, *t)
	if err != nil || hash == t.ConfigHash {
		return false, err
	}
	t.ConfigHash = hash
	return true, w.writeRow(ctx, *t)
}

// hashConfig returns the hash of the stored config of t: the hash of store, and the
// data type and the unit of each channel that the config uses. The Driver reads both
// when it starts a task, so the task needs a deploy after one of them changes. A first
// unit only names the numbers that the task writes already, so it changes nothing here.
func (w Writer) hashConfig(
	ctx context.Context,
	store config.Store,
	t Task,
) (string, error) {
	base, err := store.Hash(ctx, w.tx, t.Key)
	if err != nil || w.channels == nil {
		return base, err
	}
	targets, err := w.usedBy(ctx, t)
	if err != nil {
		return "", err
	}
	var used []channel.Key
	for _, target := range targets {
		if target.Table != string(resource.TypeChannel) {
			continue
		}
		key, err := channel.ParseKey(target.Key)
		if err != nil {
			return "", err
		}
		used = append(used, key)
	}
	if len(used) == 0 {
		return base, nil
	}
	var channels []channel.Channel
	if err = w.channels.NewRetrieve().
		Where(channel.MatchKeys(lo.Uniq(used)...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, w.tx); err != nil {
		return "", err
	}
	slices.SortFunc(channels, func(a, b channel.Channel) int {
		return cmp.Compare(a.Key(), b.Key())
	})
	h := content.NewHash()
	h.String(base)
	for _, ch := range channels {
		h.String(string(ch.DataType))
		later := !channel.IsFirstUnit(ch, ch.Unit)
		h.Bool(later)
		if later {
			h.Uint(uint64(ch.Unit))
		}
	}
	return h.Sum(), nil
}

// usedBy returns the records that the stored config of t uses.
func (w Writer) usedBy(ctx context.Context, t Task) ([]gorp.Target, error) {
	links, err := gorp.LinksOf(ctx, w.tx, gorp.Target{
		Table: config.TableName(t.Type),
		Key:   gorp.FormatKey(t.Key),
	})
	if err != nil {
		return nil, err
	}
	return lo.FilterMap(links, func(l gorp.Link, _ int) (gorp.Target, bool) {
		return l.Target, l.Kind == gorp.Use
	}), nil
}

func (w Writer) writeRow(ctx context.Context, row Task) error {
	row.Config, row.Status = nil, nil
	return w.table.NewCreate().Entry(&row).Exec(ctx, w.tx)
}

// place moves t onto the rack of the records that its stored config uses. It returns
// a validation error when those records sit on more than one rack.
func (w Writer) place(ctx context.Context, t *Task) error {
	if w.rackOf == nil {
		return nil
	}
	targets, err := w.usedBy(ctx, *t)
	if err != nil {
		return err
	}
	racks := make(set.Set[rack.Key])
	for _, target := range targets {
		r, ok, err := w.rackOf(ctx, w.tx, target)
		if err != nil {
			return err
		}
		if ok {
			racks.Add(r)
		}
	}
	switch len(racks) {
	case 0:
		return nil
	case 1:
		t.Rack = new(racks.Slice()[0])
		return nil
	default:
		return errors.Wrapf(
			validate.ErrValidation,
			"the devices of task %s must be on one rack, but they are on racks %v",
			t.Name,
			slices.Sorted(maps.Keys(racks)),
		)
	}
}

// sameKey reports whether a and b hold the same key, or are both absent.
func sameKey[K comparable](a, b *K) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Delete deletes the task with the given key, its config record, and its associated
// status.
func (w Writer) Delete(ctx context.Context, key Key, allowInternal bool) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Task](key)).
		Exec(ctx, w.tx)
}

// DeleteRacks deletes the racks with keys, their statuses, and the internal tasks they
// hold. It returns a validation error when a rack holds a device or a task that is not
// internal, or when it is embedded and is not the rack of a disabled embedded Driver.
func (w Writer) DeleteRacks(ctx context.Context, keys ...rack.Key) error {
	return w.racks.Delete(ctx, w.guardRack, keys...)
}
