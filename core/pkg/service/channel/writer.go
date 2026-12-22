// Copyright 2026 Synnax Labs, Inc.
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
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

const freeIndexNameSuffix = "_time"

// Writer creates, deletes, and renames channels within a single transaction. It creates
// storage channels when the transaction commits, before the channel records reach the
// store, and a storage error aborts the commit. A failed commit does not undo the
// storage creates that ran before the failure. It deletes the storage of deleted
// channels after the commit, and a failed storage delete raises a status. Obtain one
// from Service.NewWriter. A Writer is not safe for concurrent use.
type Writer struct {
	svc        *Service
	tx         gorp.Tx
	dispatcher actions.Dispatcher[Key, Action]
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

type createOptions struct {
	retrieveIfNameExists bool
	// freeIndex is true when the create gives each virtual, free channel with no index
	// a free index of its own.
	freeIndex bool
	// builtin is true when Declare creates the channels, which the channel limit does
	// not count.
	builtin bool
}

// limited reports whether the channel limit counts ch.
func (o createOptions) limited(ch Channel) bool { return !o.builtin && !ch.Virtual }

// CreateOption configures the behavior of a Create or CreateMany call.
type CreateOption func(*createOptions)

// FreeIndex returns a CreateOption that gives each virtual, free channel with no index
// a free index named for it in its folder, adopting a free index of that name that a
// deleted channel left there.
func FreeIndex() CreateOption {
	return func(o *createOptions) { o.freeIndex = true }
}

// ErrIndexTaken marks the error of a FreeIndex create when a folder, or a channel that
// cannot serve as an index, holds the name of the free index that the create gives a
// channel. The error also matches validate.ErrValidation. Only errors.Is of x/errors
// finds the mark; the standard library's errors.Is does not.
var ErrIndexTaken = errors.New("index name taken")

// needsFreeIndex reports whether a create with opts gives ch a free index.
func needsFreeIndex(ch Channel, opts createOptions) bool {
	return ch.LocalIndex == 0 && opts.freeIndex && ch.Virtual &&
		ch.Leaseholder == node.KeyFree
}

// RetrieveIfNameExists returns a CreateOption that, when a channel with the same name
// in the same folder already exists, populates the provided channel from the existing
// record instead of returning an error. A channel with no group matches a channel at
// the top level. A provided channel whose key holds a stored channel of the same name
// takes that channel, in any folder.
func RetrieveIfNameExists() CreateOption {
	return func(o *createOptions) { o.retrieveIfNameExists = true }
}

// SetGroup applies a set of the group to each channel with keys, moving it into g, or
// out of its group when g is nil. It first deletes each free index that
// Service.Displaced reports for the move.
func (w Writer) SetGroup(ctx context.Context, g *group.Key, keys ...Key) error {
	moves := make(map[Key]*group.Key, len(keys))
	for _, k := range keys {
		moves[k] = g
	}
	gone, err := w.svc.Displaced(ctx, w.tx, moves)
	if err != nil {
		return err
	}
	if len(gone) > 0 {
		if err = w.deleteMany(ctx, gone, false); err != nil {
			return err
		}
	}
	act := NewSetAction(SetPayload{Path: []string{"group"}, Value: g})
	for _, k := range keys {
		if _, err = w.apply(ctx, k, false, act); err != nil {
			return err
		}
	}
	return nil
}

// Apply applies the actions to the channel with the given key and attaches them to the
// transaction of w, with any actions it computes, which it returns. A rename writes
// only the channel record. A move of a channel takes its free index along unless
// another channel uses it, and deletes each free index that Service.Displaced reports.
// Apply returns an error wrapping validate.ErrValidation for an invalid action or
// result, and query.ErrNotFound when no channel has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	return w.apply(ctx, key, true, acts...)
}

// apply applies acts to the channel with key, as Apply does. It deletes the free
// indexes that a move displaces only when displace is true.
func (w Writer) apply(
	ctx context.Context,
	key Key,
	displace bool,
	acts ...Action,
) ([]Action, error) {
	var prev Channel
	if err := gorp.BindValue(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](key)), &prev).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	acts = normalizeNameActions(acts)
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
	if err = w.checkGroup(ctx, prev, next); err != nil {
		return nil, err
	}
	if err = next.Validate(); err != nil {
		return nil, err
	}
	if err = validateDescription(next); err != nil {
		return nil, err
	}
	if next.Name != prev.Name {
		if err = w.checkRename(prev, next.Name, false); err != nil {
			return nil, validate.PathedError(err, "0")
		}
	}
	// One write of the name and the group checks the name in the new group.
	if err = w.svc.table.NewCreate().Entry(&next).Exec(ctx, w.tx); err != nil {
		return nil, nameTaken(err, siblings([]Channel{next}), nil)
	}
	takes, err := w.svc.takesIndex(ctx, w.tx, key, prev.Group, next)
	if err != nil {
		return nil, err
	}
	if takes {
		if displace {
			var gone Keys
			if gone, err = w.svc.displaced(ctx, w.tx, next, nil); err != nil {
				return nil, err
			}
			if len(gone) > 0 {
				if err = w.deleteMany(ctx, gone, false); err != nil {
					return nil, err
				}
			}
		}
		if err = w.SetGroup(ctx, next.Group, next.Index()); err != nil {
			return nil, err
		}
	}
	var computed []Action
	if typed && !setsDataType(acts) {
		computed = append(computed, dataTypeAction(next.DataType))
	}
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, computed)...)
	if typed {
		if err = w.dataTypeChanged(ctx, key, next.DataType); err != nil {
			return nil, err
		}
	}
	return computed, nil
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
// validate.ErrValidation, when the data type of c cannot change to dt: c is an index
// channel or a built-in channel, or dt is not a known data type.
func (w Writer) checkTypeChange(c Channel, dt telem.DataType) error {
	var err error
	switch {
	case c.IsIndex:
		err = errors.Wrapf(
			validate.ErrValidation,
			"cannot change the data type of index channel %q",
			c.Name,
		)
	case w.svc.IsBuiltin(c.Key()):
		err = errors.Wrapf(
			validate.ErrValidation,
			"cannot change the data type of built-in channel %q",
			c.Name,
		)
	case telem.CodeOf(dt) == telem.DataTypeCodeUnknown:
		err = errors.Wrapf(validate.ErrValidation, "unknown data type %q", dt)
	default:
		return nil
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

// checkGroup checks that next, an edit of prev, sits in a group that holds channels,
// and that a built-in channel stays in its group.
func (w Writer) checkGroup(ctx context.Context, prev, next Channel) error {
	if !sameGroup(prev.Group, next.Group) && w.svc.IsBuiltin(prev.Key()) {
		return errors.Wrapf(
			validate.ErrValidation,
			"can't move built-in channel %q",
			prev.Name,
		)
	}
	return group.CheckMember(ctx, w.tx, next.Group, resource.TypeChannel, nil)
}

// takesIndex reports whether a move of ch, the channel with key, from the folder from
// to its own folder takes its index along, as snap sees it: ch has a free index, and no
// other channel uses that index.
func (s *Service) takesIndex(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
	from *group.Key,
	ch Channel,
) (bool, error) {
	idx, ok := freeIndexOf(ch)
	if !ok || sameGroup(from, ch.Group) {
		return false, nil
	}
	used, err := s.usedIndexes(ctx, snap, set.New(idx), set.New(key))
	if err != nil {
		return false, err
	}
	return !used.Contains(ch.Index()), nil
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

// CreateMany creates multiple channels, and the Core assigns the key of each. The error
// of a failed channel is a validate.PathError whose path starts with the position of
// the channel in channels.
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
	return w.create(ctx, channels, o)
}

// ChangeDataType persists dataType to the existing channel with the given key and
// attaches a set of the data type. It is the write path of the calculation graph, which
// derives the data type of each calculation output, so unlike Apply it does not refuse
// a calculated channel. It returns an error wrapping validate.ErrValidation for an
// index channel, a built-in channel, or an unknown data type.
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
// cesium.ErrOpen.
func (w Writer) Delete(ctx context.Context, key Key, allowBuiltin bool) error {
	return w.deleteMany(ctx, []Key{key}, allowBuiltin)
}

// deleteMany deletes the channels with the given keys, along with their storage. It
// also deletes the free index of each deleted channel when no other channel uses it.
// Unless allowBuiltin is true, deleting any built-in channel returns an error and no
// channels are deleted.
func (w Writer) deleteMany(ctx context.Context, keys []Key, allowBuiltin bool) error {
	keys, err := w.svc.deletion(ctx, w.tx, keys, allowBuiltin)
	if err != nil {
		return err
	}
	return w.delete(ctx, keys, nil)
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

// deletion returns the keys of the channels that a delete of keys removes, as snap
// holds them: keys and the free index of each channel in keys that no channel outside
// keys uses. Unless allowBuiltin is true, it fails with a validation error when keys
// holds a built-in channel.
func (s *Service) deletion(
	ctx context.Context,
	snap gorp.Snapshot,
	keys Keys,
	allowBuiltin bool,
) (Keys, error) {
	var deleted []Channel
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		SkipMissingKeys(), &deleted).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	deleting := set.New(keys...)
	indexes := set.New[Key]()
	for _, c := range deleted {
		if !allowBuiltin && s.IsBuiltin(c.Key()) {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"can't delete built-in channel %q",
				c.Name,
			)
		}
		if idx, ok := freeIndexOf(c); ok && !deleting.Contains(idx) {
			indexes.Add(idx)
		}
	}
	used, err := s.usedIndexes(ctx, snap, indexes, deleting)
	if err != nil {
		return nil, err
	}
	return slices.Concat(keys, indexes.Difference(used).Slice()), nil
}

// freeIndexOf returns the free index of ch, which the Core made for ch alone, and false
// when ch has none.
func freeIndexOf(ch Channel) (Key, bool) {
	return ch.Index(), ch.Free() && !ch.IsIndex && ch.LocalIndex != 0
}

// usedIndexes returns the keys in indexes that a channel outside exclude uses as its
// index. The Core keeps such an index where it is when it moves or deletes the channel
// that owns it.
func (s *Service) usedIndexes(
	ctx context.Context,
	snap gorp.Snapshot,
	indexes set.Set[Key],
	exclude set.Set[Key],
) (set.Set[Key], error) {
	used := set.New[Key]()
	if len(indexes) == 0 {
		return used, nil
	}
	var users []Channel
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(s.index.Filter(indexes.Slice()...)).
		Where(gorp.Match(func(_ gorp.Context, c *Channel) (bool, error) {
			return !exclude.Contains(c.Key()), nil
		})), &users).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	for _, c := range users {
		used.Add(c.Index())
	}
	return used, nil
}

// Rename renames the channel with the given key to newName, and checks only newName, as
// RenameMany does. Unless allowBuiltin is true, renaming a built-in channel returns an
// error.
func (w Writer) Rename(
	ctx context.Context, key Key, newName string, allowBuiltin bool,
) error {
	return w.RenameMany(ctx, []Key{key}, []string{newName}, allowBuiltin)
}

// RenameMany renames the channels with the given keys to the corresponding entries in
// newNames, which must be parallel to keys, and attaches a rename action for each one.
// Unless allowBuiltin is true, renaming any built-in channel returns an error. It
// checks only the new names, so it also renames a stored channel that a newer rule
// refuses, such as one with no data type.
func (w Writer) RenameMany(
	ctx context.Context, keys []Key, newNames []string, allowBuiltin bool,
) error {
	newNames = normalizeNames(newNames)
	if err := w.rename(ctx, keys, newNames, allowBuiltin); err != nil {
		return err
	}
	for i, k := range keys {
		w.dispatcher.Attach(
			w.tx,
			k,
			NewRenameAction(RenamePayload{Name: newNames[i]}),
		)
	}
	return nil
}

// create orchestrates channel creation: it validates names, resolves existing channels,
// makes free indexes, allocates keys through the distribution allocator, and writes the
// rich channel records to the table.
func (w Writer) create(
	ctx context.Context,
	_channels *[]Channel,
	opts createOptions,
) error {
	channels := *_channels
	if err := w.validateCreate(ctx, channels); err != nil {
		return err
	}
	var keys Keys
	if opts.retrieveIfNameExists && slices.ContainsFunc(channels, func(c Channel) bool {
		return c.LocalKey != 0
	}) {
		keys = KeysFromChannels(channels)
	}
	w.prepareCreate(channels)
	var (
		stored set.Set[int]
		err    error
	)
	// Reset channels that already exist to their stored records before index
	// synthesis, so an existing channel keeps its stored index.
	if opts.retrieveIfNameExists {
		if stored, err = w.svc.resetStored(ctx, w.tx, channels, keys); err != nil {
			return err
		}
	}
	if err = checkCreatedNames(channels, stored, *w.svc.cfg.ValidateNames); err != nil {
		return err
	}
	if err = validateLeasedVirtual(channels, stored); err != nil {
		return err
	}
	// Make a free index for each channel that needs one and has none, new or stored.
	indexChannels, calcNeedingIndex, owners, err := synthesizeIndexes(channels, opts)
	if err != nil {
		return err
	}
	// An error names a position in the request, so an index channel takes the position
	// of its channel.
	requested := make([]int, len(channels), len(channels)+len(owners))
	for i := range requested {
		requested[i] = i
	}
	requested = append(requested, owners...)
	if err = w.adoptIndexes(ctx, indexChannels); err != nil {
		return err
	}
	channels = append(channels, indexChannels...)
	written, err := w.allocateNew(ctx, channels, requested, opts)
	if err != nil {
		return err
	}
	if err = w.heal(ctx, created(channels, written), nil); err != nil {
		return err
	}
	linked, err := w.linkStoredIndexes(ctx, channels, calcNeedingIndex)
	if err != nil {
		return err
	}
	written = append(written, linked...)
	*_channels = channels
	if err = w.attachCreates(ctx, lo.Uniq(written)); err != nil {
		return err
	}
	if len(linked) == 0 || w.svc.cfg.AnnounceLinked == nil {
		return nil
	}
	return w.svc.cfg.AnnounceLinked(ctx, w.tx, w, linked...)
}

// validateDescription returns a validation error when the description of ch is not
// valid UTF-8, which has no length in characters.
func validateDescription(ch Channel) error {
	if utf8.ValidString(ch.Description) {
		return nil
	}
	return validate.PathedError(validate.Errorf("must be valid UTF-8"), "description")
}

// validateCreate validates each channel and its group. checkCreatedNames checks the
// names once the create knows which channels exist.
func (w Writer) validateCreate(ctx context.Context, channels []Channel) error {
	for i, ch := range channels {
		if err := ch.Validate(); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
		if err := validateDescription(ch); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
		if err := validateConcurrency(ch); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
		if err := group.CheckMember(
			ctx,
			w.tx,
			ch.Group,
			resource.TypeChannel,
			nil,
		); err != nil {
			return validate.PathedError(err, strconv.Itoa(i))
		}
	}
	return nil
}

// checkCreatedNames puts the name of each channel that the create writes in NFC and
// checks it against the name rule. A channel at a position in stored keeps the name of
// its stored record, which a Core that ran with the old flag may have made. The sibling
// index refuses a name that another channel holds in its folder when the create writes.
func checkCreatedNames(
	channels []Channel,
	stored set.Set[int],
	identifiers bool,
) error {
	for i := range channels {
		if stored.Contains(i) {
			continue
		}
		channels[i].Name = normalizeName(channels[i].Name)
		if err := checkNameRule(channels[i].Name, identifiers); err != nil {
			return validate.PathedError(err, strconv.Itoa(i), "name")
		}
	}
	// A repeat fails here, so a clash of sibling names names one position.
	return validateRepeatedNames(siblings(channels))
}

// validateLeasedVirtual refuses a leased virtual channel that the create writes and
// that has an index or is an index. A channel at a position in stored keeps its record.
func validateLeasedVirtual(channels []Channel, stored set.Set[int]) error {
	for i, ch := range channels {
		if stored.Contains(i) || !ch.Distribution().LeasedVirtual() {
			continue
		}
		if ch.LocalIndex != 0 {
			return validate.PathedError(
				errors.Wrap(
					validate.ErrValidation,
					"virtual channel cannot be indexed",
				),
				strconv.Itoa(i),
				"index",
			)
		}
		if ch.IsIndex {
			return validate.PathedError(
				errors.Wrap(
					validate.ErrValidation,
					"virtual channel cannot be an index",
				),
				strconv.Itoa(i),
				"is_index",
			)
		}
	}
	return nil
}

// prepareCreate sets the leaseholder of each channel and clears its local key, which
// the Core assigns.
func (w Writer) prepareCreate(channels []Channel) {
	for i, ch := range channels {
		if ch.Leaseholder == 0 {
			channels[i].Leaseholder = w.svc.cfg.HostKey
		}
		channels[i].LocalKey = 0
	}
}

// addPosition adds at to positions, making positions on first use, so a create that
// resets no channel allocates no set.
func addPosition(positions set.Set[int], at int) set.Set[int] {
	if positions == nil {
		positions = make(set.Set[int])
	}
	positions.Add(at)
	return positions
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
	var reset set.Set[int]
	places := siblings(channels)
	for i := range places {
		places[i].Name = normalizeName(places[i].Name)
	}
	keyed := lo.Filter(keys, func(k Key, _ int) bool { return k.LocalKey() != 0 })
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
					reset = addPosition(reset, i)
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
		if i, ok := lo.Find(at[siblingOf(e.Group, e.Name)], func(i int) bool {
			return !reset.Contains(i)
		}); ok {
			channels[i] = e
			reset = addPosition(reset, i)
		}
	}
	return reset, nil
}

// synthesizeIndexes returns a new index channel for each channel that needs a free
// index and has none, the positions of those channels in channels, and the position of
// the channel of each new index channel.
func synthesizeIndexes(
	channels []Channel,
	opts createOptions,
) ([]Channel, []int, []int, error) {
	indexChannels := make([]Channel, 0, len(channels))
	calcNeedingIndex := make([]int, 0)
	var owners []int
	batchPositions := make(map[group.Sibling]int, len(channels))
	for i, ch := range channels {
		batchPositions[siblingOf(ch.Group, ch.Name)] = i
	}
	for i, ch := range channels {
		if !needsFreeIndex(ch, opts) {
			continue
		}
		indexName := ch.Name + freeIndexNameSuffix
		if bi, inBatch := batchPositions[siblingOf(ch.Group, indexName)]; inBatch {
			// An in-batch channel can only serve as the index if it satisfies the same
			// predicate as an adopted existing index. Adopting a host-leased or
			// persisted index would graft its LocalKey into the free keyspace of the
			// channel, producing an index key that resolves to the wrong channel.
			if !isFreeIndex(channels[bi]) {
				return nil, nil, nil, errors.Wrapf(
					validate.ErrValidation,
					"channel %q in the same request cannot serve as the index for calculated channel %q",
					indexName,
					ch.Name,
				)
			}
			calcNeedingIndex = append(calcNeedingIndex, i)
			continue
		}
		indexChannels = append(indexChannels, Channel{
			Name:        indexName,
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Virtual:     true,
			Leaseholder: node.KeyFree,
			Group:       ch.Group,
		})
		calcNeedingIndex = append(calcNeedingIndex, i)
		owners = append(owners, i)
	}
	return indexChannels, calcNeedingIndex, owners, nil
}

// isFreeIndex reports whether ch can serve as the index of a free channel.
func isFreeIndex(ch Channel) bool {
	return ch.IsIndex && ch.Virtual && ch.Leaseholder == node.KeyFree &&
		ch.DataType == telem.TimestampT
}

// adoptIndexes resolves each of indexChannels against the channel of its name in its
// folder. A compatible index, such as one left behind by a deleted free channel,
// replaces its entry in indexChannels. An incompatible channel is a validation error
// marked with ErrIndexTaken.
func (w Writer) adoptIndexes(ctx context.Context, indexChannels []Channel) error {
	if len(indexChannels) == 0 {
		return nil
	}
	places := siblings(indexChannels)
	var existing []Channel
	if err := w.svc.NewRetrieve().
		Where(MatchSiblings(places...)).
		Entries(&existing).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	at := positions(places)
	for _, ex := range existing {
		if !isFreeIndex(ex) {
			return errors.Mark(errors.Wrapf(
				validate.ErrValidation,
				"channel %q already exists and cannot serve as the index for a "+
					"calculated channel",
				ex.Name,
			), ErrIndexTaken)
		}
		indexChannels[at[siblingOf(ex.Group, ex.Name)][0]] = ex
	}
	return nil
}

// allocateNew allocates local keys for the channels without one through the
// distribution allocator, writes them, and returns their keys. An error names the
// position in requested of the channel that a name index refuses.
func (w Writer) allocateNew(
	ctx context.Context,
	channels []Channel,
	requested []int,
	opts createOptions,
) (Keys, error) {
	newIndices := make([]int, 0, len(channels))
	minimal := make([]channel.Channel, 0, len(channels))
	for i, ch := range channels {
		if ch.LocalKey == 0 {
			newIndices = append(newIndices, i)
			minimal = append(minimal, ch.Distribution())
		}
	}
	if err := w.allocateAndWrite(
		ctx,
		channels,
		requested,
		newIndices,
		minimal,
		opts,
	); err != nil {
		return nil, err
	}
	written := make(Keys, 0, len(newIndices))
	for _, i := range newIndices {
		written = append(written, channels[i].Key())
	}
	return written, nil
}

// linkStoredIndexes persists the index of each stored free channel at the positions
// calcNeedingIndex whose index channel was just created. It returns the keys of the
// channels it updates.
func (w Writer) linkStoredIndexes(
	ctx context.Context,
	channels []Channel,
	calcNeedingIndex []int,
) (Keys, error) {
	var linked Keys
	for _, idx := range calcNeedingIndex {
		ch := channels[idx]
		if ch.LocalKey == 0 || ch.LocalIndex == 0 {
			continue
		}
		exists, err := w.svc.NewRetrieve().Where(MatchKeys(ch.Key())).Exists(ctx, w.tx)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		if err = w.svc.table.NewUpdate().
			Where(gorp.MatchKeys[Key, *Channel](ch.Key())).
			Change(func(_ gorp.Context, c *Channel) *Channel {
				c.LocalIndex = ch.LocalIndex
				return c
			}).
			Exec(ctx, w.tx); err != nil {
			return nil, err
		}
		linked = append(linked, ch.Key())
	}
	return linked, nil
}

func validateConcurrency(ch Channel) error {
	switch ch.Concurrency {
	case control.ConcurrencyExclusive:
		return nil
	case control.ConcurrencyShared:
		if ch.Virtual {
			return nil
		}
		return validate.PathedError(
			errors.Wrap(
				validate.ErrValidation,
				"only virtual channels can have shared concurrency",
			),
			"concurrency",
		)
	default:
		return validate.PathedError(
			errors.Wrapf(
				validate.ErrValidation,
				"%d is not a valid concurrency",
				ch.Concurrency,
			),
			"concurrency",
		)
	}
}

func sameGroup(a, b *group.Key) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// attachCreates attaches a create action that holds the stored channel for each key.
func (w Writer) attachCreates(ctx context.Context, keys Keys) error {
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
	return nil
}

// allocateAndWrite enforces the channel limit, then allocates keys for the new channels
// and writes them to the table. When the transaction commits, it creates their storage
// channels and records them in the external non-virtual set. An error names the
// position in requested of the channel that a name index refuses.
func (w Writer) allocateAndWrite(
	ctx context.Context,
	channels []Channel,
	requested []int,
	newIndices []int,
	minimal []channel.Channel,
	opts createOptions,
) error {
	if err := w.refuseTakenNames(ctx, channels, requested, newIndices); err != nil {
		return err
	}
	if err := w.checkLimit(channels, newIndices, opts); err != nil {
		return err
	}
	toCreate := make([]Channel, 0, len(newIndices))
	var allocated []channel.Channel
	if len(minimal) != 0 {
		var err error
		if allocated, err = w.svc.cfg.Channel.Allocate(ctx, minimal); err != nil {
			return err
		}
		for j, i := range newIndices {
			channels[i].LocalKey = allocated[j].LocalKey
			channels[i].LocalIndex = allocated[j].LocalIndex
			toCreate = append(toCreate, channels[i])
		}
	}

	linkFreeIndexes(channels, toCreate, opts)

	externalCreatedKeys := make(Keys, 0, len(toCreate))
	for _, ch := range toCreate {
		if opts.limited(ch) {
			externalCreatedKeys = append(externalCreatedKeys, ch.Key())
		}
	}
	if err := w.validateStored(ctx, toCreate); err != nil {
		return err
	}
	// A data channel's index must exist before the data channel is written.
	slices.SortStableFunc(toCreate, indexesFirst)
	if err := w.svc.table.NewCreate().
		Exclusive().
		Entries(new(lo.ToSlicePtr(toCreate))).
		Exec(ctx, w.tx); err != nil {
		// A request repeats no name in a folder (validateRepeatedNames), so a clash
		// sits at one position.
		return nameTaken(err, siblings(channels), requested)
	}
	gorp.BeforeCommit(w.tx, func(context.Context) error {
		w.svc.mu.Lock()
		w.svc.mu.externalNonVirtualSet.Insert(externalCreatedKeys...)
		w.svc.mu.Unlock()
		return nil
	})
	madeIndex := slices.ContainsFunc(toCreate, recordsClock)
	gorp.AfterEnd(w.tx, func(committed bool) {
		if committed {
			if madeIndex {
				w.svc.syncRecordedClocks(context.Background())
			}
			return
		}
		w.svc.mu.Lock()
		w.svc.mu.externalNonVirtualSet.Remove(externalCreatedKeys...)
		w.svc.mu.Unlock()
	})
	return nil
}

// validateStored refuses a channel of toCreate that has storage and the wrong shape for
// it: no data type, an index that does not store timestamps, a data channel with no
// index, or an index that is not an index channel. The table refuses an index that does
// not exist.
func (w Writer) validateStored(ctx context.Context, toCreate []Channel) error {
	byKey := make(map[Key]Channel, len(toCreate))
	for _, ch := range toCreate {
		byKey[ch.Key()] = ch
	}
	var outside Keys
	for _, ch := range toCreate {
		if ch.Free() || ch.Virtual {
			continue
		}
		if err := validateStoredShape(ch); err != nil {
			return err
		}
		if _, ok := byKey[ch.Index()]; !ch.IsIndex && !ok {
			outside = append(outside, ch.Index())
		}
	}
	var indexes []Channel
	if err := gorp.BindValues(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](outside...)).
		SkipMissingKeys(), &indexes).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, index := range indexes {
		byKey[index.Key()] = index
	}
	for _, ch := range toCreate {
		if ch.Free() || ch.Virtual || ch.IsIndex {
			continue
		}
		if index, ok := byKey[ch.Index()]; ok && !index.IsIndex {
			return validate.PathedError(channel.Error{
				Key: index.Key(),
				Err: errors.Wrap(validate.ErrValidation, "not an index"),
			}, "index")
		}
	}
	return nil
}

// validateStoredShape refuses a channel with storage that has no data type, that is an
// index with a type other than timestamp, or that is a data channel with no index.
func validateStoredShape(ch Channel) error {
	v := validate.New()
	v.NotEmptyString("data_type", ch.DataType)
	if ch.IsIndex {
		v.Ternary(
			"data_type",
			ch.DataType != telem.TimestampT,
			"index channel must be of type timestamp",
		)
	} else {
		v.Ternary("index", ch.LocalIndex == 0, "non-indexed channel must have an index")
	}
	return v.Error()
}

// refuseTakenNames refuses a channel at newIndices in channels whose name a channel or
// a folder holds in its folder, before any key is allocated, so that the create uses no
// key. It marks the error of a free index that the create makes with ErrIndexTaken. A
// made index takes the position in requested of its channel. It returns the error that
// the sibling index returns at commit, which stays the rule for every write path.
func (w Writer) refuseTakenNames(
	ctx context.Context,
	channels []Channel,
	requested []int,
	newIndices []int,
) error {
	for _, i := range newIndices {
		s := siblingOf(channels[i].Group, channels[i].Name)
		holder, found, err := w.svc.indexes.sibling.Taken(ctx, w.tx, s)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		clash := nameTaken(gorp.UniqueError{
			Space:  group.SiblingSpace(resource.TypeChannel),
			Holder: holder,
			Value:  s,
		}, siblings(channels), requested)
		if requested[i] != i {
			return errors.Mark(clash, ErrIndexTaken)
		}
		return clash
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
	externalNewCount := 0
	for _, i := range newIndices {
		if opts.limited(channels[i]) {
			externalNewCount++
		}
	}
	if externalNewCount == 0 {
		return nil
	}
	w.svc.mu.RLock()
	count := w.svc.mu.externalNonVirtualSet.Size()
	w.svc.mu.RUnlock()
	return w.svc.cfg.Limit(types.Uint20(int(count) + externalNewCount))
}

// linkFreeIndexes links each channel in toCreate that needs a free index to its index
// channel in channels, by setting the LocalIndex of the channel to the LocalKey of the
// index.
func linkFreeIndexes(channels, toCreate []Channel, opts createOptions) {
	indexKeys := make(map[group.Sibling]LocalKey, len(channels))
	for _, ch := range channels {
		if ch.IsIndex {
			indexKeys[siblingOf(ch.Group, ch.Name)] = ch.LocalKey
		}
	}
	link := func(chs []Channel) {
		for i := range chs {
			if !needsFreeIndex(chs[i], opts) {
				continue
			}
			index := siblingOf(chs[i].Group, chs[i].Name+freeIndexNameSuffix)
			if k, ok := indexKeys[index]; ok {
				chs[i].LocalIndex = k
			}
		}
	}
	link(toCreate)
	link(channels)
}

// indexesFirst orders an index channel before a channel that is not an index.
func indexesFirst(a, b Channel) int {
	switch {
	case a.IsIndex == b.IsIndex:
		return 0
	case a.IsIndex:
		return -1
	default:
		return 1
	}
}

// checkNameRule returns a validation error when name breaks the name rule. A Core that
// validates names takes identifiers only. Otherwise it takes any name but one that
// holds a '.' or invalid UTF-8, which a path cannot hold. It leaves an empty name to
// its caller.
func checkNameRule(name string, identifiers bool) error {
	switch {
	case name == "":
		return nil
	case identifiers && !validate.IsIdentifier(name):
		return errors.Wrapf(
			validate.ErrValidation,
			"channel name '%s' contains invalid characters. Only letters, digits, and "+
				"underscores are allowed, and it cannot start with a digit",
			name,
		)
	case !identifiers && (strings.ContainsRune(name, '.') || !utf8.ValidString(name)):
		return errors.Wrapf(
			validate.ErrValidation,
			"channel name '%s' cannot hold a '.' or invalid UTF-8",
			name,
		)
	}
	return nil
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

// siblingOf returns the place of a channel named name in the folder g, or at the top
// level when g is nil.
func siblingOf(g *group.Key, name string) group.Sibling {
	s := group.Sibling{Name: name}
	if g != nil {
		s.Parent = *g
	}
	return s
}

// siblings returns the place of each of channels.
func siblings(channels []Channel) []group.Sibling {
	out := make([]group.Sibling, len(channels))
	for i, ch := range channels {
		out[i] = siblingOf(ch.Group, ch.Name)
	}
	return out
}

// nameTaken returns err as a validation error at the request position of the channel
// whose name clashes when err is a clash of sibling names, and returns err unchanged
// otherwise. places holds the place of each channel of the request, and requested holds
// the request position of each, or is nil when they match. errors.As finds the
// gorp.UniqueError of the clash in the error.
func nameTaken(err error, places []group.Sibling, requested []int) error {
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
	if requested != nil {
		i = requested[i]
	}
	return validate.PathedError(group.SiblingError(err), strconv.Itoa(i))
}

func (w Writer) delete(
	ctx context.Context,
	keys Keys,
	planned *gorp.DeleteEffects,
) error {
	del := w.svc.table.NewDelete().Held(w.svc.tombstones.held)
	if planned != nil {
		del = del.Planned(*planned)
	}
	var (
		claimed      Keys
		droppedIndex bool
	)
	if err := del.
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		Guard(func(_ gorp.Context, c *Channel) error {
			if !c.Key().Free() {
				claimed = append(claimed, c.Key())
			}
			droppedIndex = droppedIndex || recordsClock(*c)
			return nil
		}).
		Exec(ctx, w.tx); err != nil {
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
		if droppedIndex {
			w.svc.syncRecordedClocks(context.Background())
		}
		if release != nil {
			// A hook must not commit, so the storage delete runs on the drops worker.
			w.svc.drops.push(pending, release)
		}
	})
	return nil
}

// rename renames the channels with keys to names, which must be in NFC.
func (w Writer) rename(
	ctx context.Context,
	keys Keys,
	names []string,
	allowBuiltin bool,
) error {
	if len(keys) != len(names) {
		return errors.Wrap(
			validate.ErrValidation,
			"keys and names must be the same length",
		)
	}
	var renamed []Channel
	if err := gorp.BindValues(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](keys...)), &renamed).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	folders := make(map[Key]*group.Key, len(renamed))
	for _, c := range renamed {
		folders[c.Key()] = c.Group
	}
	places := make([]group.Sibling, len(keys))
	for i, key := range keys {
		places[i] = siblingOf(folders[key], names[i])
	}
	if err := validateRepeatedNames(places); err != nil {
		return err
	}
	if err := checkChainedRenames(renamed, keys, places); err != nil {
		return nameTaken(err, places, nil)
	}
	at := make(map[Key]int, len(keys))
	for i, key := range keys {
		at[key] = i
	}
	if err := w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		ChangeErr(func(_ gorp.Context, c *Channel) (*Channel, error) {
			i := at[c.Key()]
			next := names[i]
			if err := w.svc.checkRename(*c, next, allowBuiltin); err != nil {
				return nil, validate.PathedError(err, strconv.Itoa(i))
			}
			c.Name = next
			return c, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nameTaken(err, places, nil)
	}
	return nil
}

// checkRename returns a validation error when c cannot take the name next. It checks
// only the name, so a rename keeps each other field that a newer rule refuses. A stored
// name that the rule refuses stays writable while a rename keeps it, in any normal
// form.
func (s *Service) checkRename(c Channel, next string, allowBuiltin bool) error {
	if !allowBuiltin && s.IsBuiltin(c.Key()) {
		return errors.Wrapf(
			validate.ErrValidation,
			"can't rename built-in channel %q",
			c.Name,
		)
	}
	v := validate.New()
	if v.NotEmptyString("name", next) {
		return v.Error()
	}
	if next == normalizeName(c.Name) {
		return nil
	}
	return validate.PathedError(checkNameRule(next, *s.cfg.ValidateNames), "name")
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
	place := siblingOf(c.Group, name)
	holder, found, err := s.indexes.sibling.Taken(ctx, snap, place)
	if err != nil || !found {
		return err
	}
	if allowed != nil {
		id := resource.ID{Type: resource.Type(holder.Table), Key: holder.Key}
		if ok, err := allowed(id); err != nil || !ok {
			return err
		}
	}
	return nameTaken(gorp.UniqueError{
		Space:  group.SiblingSpace(resource.TypeChannel),
		Holder: holder,
		Value:  place,
	}, []group.Sibling{place}, nil)
}

// checkChainedRenames returns the clash of a rename of a channel to the name that
// another channel of the same request, renamed, holds now in the same folder. places
// holds the place that each of keys takes. The rename writes one channel at a time, so
// without it the outcome would depend on which channel has the lower key.
func checkChainedRenames(renamed []Channel, keys Keys, places []group.Sibling) error {
	held := make(map[group.Sibling]Key, len(renamed))
	for _, c := range renamed {
		held[siblingOf(c.Group, c.Name)] = c.Key()
	}
	for i, s := range places {
		if k, ok := held[s]; ok && k != keys[i] {
			return gorp.UniqueError{
				Space:  group.SiblingSpace(resource.TypeChannel),
				Holder: gorp.NewTarget(tableName, k),
				Value:  s,
			}
		}
	}
	return nil
}

// positions maps each value in vals to the positions that hold it, in ascending order.
func positions[T comparable](vals []T) map[T][]int {
	pos := make(map[T][]int, len(vals))
	for i, v := range vals {
		pos[v] = append(pos[v], i)
	}
	return pos
}
