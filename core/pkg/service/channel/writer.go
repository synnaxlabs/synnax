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
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

const calculatedIndexNameSuffix = "_time"

// Writer creates, deletes, and renames channels within a single transaction. It infers
// DataTypes for calculated channels before persisting. It creates storage channels when
// the transaction commits, before the channel records reach the store, and a storage
// error aborts the commit. A failed commit does not undo the storage creates that ran
// before the failure. It deletes the storage of deleted channels after the commit, and
// a failed storage delete raises a status. Obtain one from Service.NewWriter. A Writer
// is not safe for concurrent use.
type Writer struct {
	svc        *Service
	tx         gorp.Tx
	analyzer   *CalculationAnalyzer
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

type createOptions struct {
	retrieveIfNameExists bool
	// builtin is true when Declare creates the channels, which the channel limit does
	// not count.
	builtin bool
}

// limited reports whether the channel limit counts ch.
func (o createOptions) limited(ch Channel) bool { return !o.builtin && !ch.Virtual }

// CreateOption configures the behavior of a Create or CreateMany call.
type CreateOption func(*createOptions)

// RetrieveIfNameExists returns a CreateOption that, when a channel with the same name
// or key already exists, populates the provided channel from the existing record
// instead of returning an error.
func RetrieveIfNameExists() CreateOption {
	return func(o *createOptions) { o.retrieveIfNameExists = true }
}

// SetGroup applies a set of the group to each channel with keys, moving it into g, or
// out of its group when g is nil.
func (w Writer) SetGroup(ctx context.Context, g *group.Key, keys ...Key) error {
	set := NewSetAction(SetPayload{Path: []string{"group"}, Value: g})
	for _, k := range keys {
		if _, err := w.Apply(ctx, k, set); err != nil {
			return err
		}
	}
	return nil
}

// Apply applies the actions to the channel with the given key and attaches them to the
// transaction of w. An edit of the expression or operations infers the data type again,
// and Apply attaches and returns a set of a changed data type. A rename writes only the
// channel record. Apply returns an error wrapping validate.ErrValidation for an invalid
// action or result, and query.ErrNotFound when no channel has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var prev Channel
	if err := w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](key)).
		Entry(&prev).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	acts = normalizeNameActions(acts)
	next, err := Reduce(prev, acts...)
	if err != nil {
		return nil, err
	}
	if err = w.checkGroup(ctx, prev, next); err != nil {
		return nil, err
	}
	if next.Expression != prev.Expression ||
		!slices.Equal(next.Operations, prev.Operations) {
		if !prev.IsCalculated() || !next.IsCalculated() {
			return nil, errors.Wrap(
				validate.ErrValidation,
				"only a calculated channel can change its expression or operations, "+
					"and its expression cannot be empty",
			)
		}
		result, err := w.analyzer.Analyze(ctx, next)
		if err != nil {
			return nil, err
		}
		next.DataType = result.ChanDataType
	}
	// Validate after the analysis, so an expression edit can repair a stored channel
	// with no data type.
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
		return nil, nameTaken(err, []string{next.Name}, nil)
	}
	// Opening the service clears the index of a calculated channel when it is missing.
	takes, err := w.svc.takesIndex(ctx, w.tx, key, prev.Group, next)
	if err != nil {
		return nil, err
	}
	if takes {
		if err = w.SetGroup(ctx, next.Group, next.Index()); err != nil {
			return nil, err
		}
	}
	if next.Expression != prev.Expression {
		w.stampExpressions(key)
	}
	var computed []Action
	if next.DataType != prev.DataType {
		computed = append(computed, dataTypeAction(next.DataType))
	}
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, computed)...)
	return computed, nil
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
// to its own folder takes its index along, as snap sees it: ch is calculated, has an
// index of its own, and no other channel uses that index.
func (s *Service) takesIndex(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
	from *group.Key,
	ch Channel,
) (bool, error) {
	if !ch.IsCalculated() || ch.LocalIndex == 0 || sameGroup(from, ch.Group) {
		return false, nil
	}
	used, err := s.usedIndexes(ctx, snap, set.New(ch.Index()), set.New(key))
	if err != nil {
		return false, err
	}
	return !used.Contains(ch.Index()), nil
}

// dataTypeAction returns the action that sets the data type of a channel to dt.
func dataTypeAction(dt telem.DataType) Action {
	return NewSetAction(SetPayload{Path: []string{"data_type"}, Value: dt})
}

// Create creates a single channel, inferring the DataType if it is calculated. It
// returns an error wrapping validate.ErrValidation when c is calculated and a channel
// with its key exists.
func (w Writer) Create(ctx context.Context, c *Channel, opts ...CreateOption) error {
	channels := []Channel{*c}
	if err := w.CreateMany(ctx, &channels, opts...); err != nil {
		return err
	}
	*c = channels[0]
	return nil
}

// CreateMany creates multiple channels, inferring and assigning DataTypes for any
// calculated channels in the batch by analyzing their expressions. Channels within the
// batch may reference each other by name. A calculated channel whose expression fails
// to analyze (invalid syntax or unresolved dependencies) aborts the entire call with
// the analysis error, so callers get fail-fast validation. The Core assigns the key of
// a channel that is not calculated. CreateMany returns an error wrapping
// validate.ErrValidation when a calculated channel's key exists.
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
	for i, ch := range *channels {
		if !ch.IsCalculated() {
			continue
		}
		result, err := w.analyzer.Analyze(ctx, ch)
		if err != nil {
			return err
		}
		(*channels)[i].DataType = result.ChanDataType
	}
	return w.create(ctx, channels, o)
}

// ChangeDataType persists dataType to the already-existing channel with the given key,
// without analyzing its expression. It is the calculation graph's write path for the
// calculated-channel DataTypes it derives via a cross-channel fixpoint: the graph is
// their source of truth, so re-deriving them here — as CreateMany would — is both
// redundant and, for interdependent channels analyzed in one pass against pre-update
// storage, incorrect. It returns an error that wraps validate.ErrValidation if the
// target channel is not calculated, since a non-calculated channel's DataType is fixed
// by its persistent storage. It attaches a set of the data type.
func (w Writer) ChangeDataType(
	ctx context.Context, key Key, dataType telem.DataType,
) error {
	if err := w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, Channel](key)).
		ChangeErr(func(_ gorp.Context, c Channel) (Channel, error) {
			if !c.IsCalculated() {
				return Channel{}, errors.Wrapf(
					validate.ErrValidation,
					"cannot change the data type of non-calculated channel %q",
					c.Name,
				)
			}
			c.DataType = dataType
			if err := c.Validate(); err != nil {
				return Channel{}, err
			}
			return c, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, dataTypeAction(dataType))
	return nil
}

// Delete deletes the channel with the given key, along with its storage. Unless
// allowBuiltin is true, deleting a built-in channel returns an error. When a writer
// holds the channel, the commit of the transaction fails with an error that wraps
// cesium.ErrOpen.
func (w Writer) Delete(ctx context.Context, key Key, allowBuiltin bool) error {
	return w.deleteMany(ctx, []Key{key}, allowBuiltin)
}

// deleteMany deletes the channels with the given keys, along with their storage. It
// also deletes the index of each deleted calculated channel that no other channel uses.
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

// DeleteManyByNames deletes the channels with the given names, compared in NFC. Unless
// allowBuiltin is true, deleting any built-in channel returns an error and no channels
// are deleted. When a writer holds one of the channels, the commit of the transaction
// fails with an error that wraps cesium.ErrOpen.
func (w Writer) DeleteManyByNames(
	ctx context.Context, names []string, allowBuiltin bool,
) error {
	var res []Channel
	if err := w.svc.NewRetrieve().
		Where(MatchNames(normalizeNames(names)...)).
		Entries(&res).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	return w.deleteMany(ctx, KeysFromChannels(res), allowBuiltin)
}

// deletion returns the keys of the channels that a delete of keys removes, as snap
// holds them: keys and the index of each calculated channel in keys that no channel
// outside keys uses. Unless allowBuiltin is true, it fails with a validation error when
// keys holds a built-in channel.
func (s *Service) deletion(
	ctx context.Context,
	snap gorp.Snapshot,
	keys Keys,
	allowBuiltin bool,
) (Keys, error) {
	var deleted []Channel
	if err := s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](keys...)).
		SkipMissingKeys().
		Entries(&deleted).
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
		if c.IsCalculated() && c.LocalIndex != 0 && !deleting.Contains(c.Index()) {
			indexes.Add(c.Index())
		}
	}
	used, err := s.usedIndexes(ctx, snap, indexes, deleting)
	if err != nil {
		return nil, err
	}
	return slices.Concat(keys, indexes.Difference(used).Slice()), nil
}

// usedIndexes returns the keys in indexes that a channel outside exclude uses as its
// index. The Core keeps such an index where it is when it moves or deletes the
// calculated channel that owns it.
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
	if err := s.table.NewRetrieve().
		Where(s.index.Filter(indexes.Slice()...)).
		Where(gorp.Match(func(_ gorp.Context, c *Channel) (bool, error) {
			return !exclude.Contains(c.Key()), nil
		})).
		Entries(&users).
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

// create orchestrates channel creation: it validates names, preprocesses calculated
// channels, resolves existing channels, allocates keys through the distribution
// allocator, and writes the rich channel records to the table.
func (w Writer) create(
	ctx context.Context,
	_channels *[]Channel,
	opts createOptions,
) error {
	channels := *_channels
	if err := w.validateCreate(ctx, channels); err != nil {
		return err
	}
	if err := w.prepareCreate(channels); err != nil {
		return err
	}
	stored, err := w.resetStoredKeys(ctx, channels, opts)
	if err != nil {
		return err
	}
	// Reset channels that already exist by name to their stored records before index
	// synthesis, so an existing calculated channel keeps its stored index.
	if opts.retrieveIfNameExists {
		if stored, err = w.resetStoredNames(ctx, channels, stored); err != nil {
			return err
		}
	}
	if err = checkCreatedNames(channels, stored, *w.svc.cfg.ValidateNames); err != nil {
		return err
	}
	if err = validateLeasedVirtual(channels, stored); err != nil {
		return err
	}
	// Auto-create index channels for calculated channels that do not yet have one (both
	// brand-new calculated channels and existing ones missing an index).
	indexChannels, calcNeedingIndex, owners, err := synthesizeIndexes(channels)
	if err != nil {
		return err
	}
	// An error names a position in the request, so an index channel takes the position
	// of its calculated channel.
	requested := make([]int, len(channels), len(channels)+len(owners))
	for i := range requested {
		requested[i] = i
	}
	requested = append(requested, owners...)
	regroup, err := w.adoptIndexes(ctx, indexChannels)
	if err != nil {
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
	for idx, g := range regroup {
		if err = w.SetGroup(ctx, g, indexChannels[idx].Key()); err != nil {
			return atOwner(err, owners[idx])
		}
	}
	*_channels = channels
	var calculated Keys
	for _, c := range channels {
		if c.IsCalculated() {
			calculated = append(calculated, c.Key())
		}
	}
	w.stampExpressions(calculated...)
	return w.attachCreates(ctx, lo.Uniq(written))
}

// atOwner returns err, the error of a move of one adopted index, with the position that
// starts its path set to owner: the position in the request of the calculated channel
// that adopts the index.
func atOwner(err error, owner int) error {
	pe, ok := errors.AsType[validate.PathError](err)
	if !ok || len(pe.Path) == 0 {
		return err
	}
	path := append([]string{strconv.Itoa(owner)}, pe.Path[1:]...)
	return validate.PathedError(pe.Err, path...)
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
// its stored record, which a Core that ran with the old flag may have made. The name
// index refuses a name that another channel holds when the create writes.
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
	// A repeat fails here on every Core, so a clash of the name index names one
	// position.
	return validateRepeatedNames(Names(channels))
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

// prepareCreate sets the leaseholder of each channel. A calculated channel is virtual
// and free, and only a calculated channel keeps its local key.
func (w Writer) prepareCreate(channels []Channel) error {
	for i, ch := range channels {
		if ch.Leaseholder == 0 {
			channels[i].Leaseholder = w.svc.cfg.HostKey
		}
		if ch.IsCalculated() {
			if ch.LocalIndex != 0 && ch.LocalKey == 0 {
				return validate.PathedError(
					errors.Wrap(
						validate.ErrValidation,
						"calculated channels cannot specify an index manually",
					),
					"local_index",
				)
			}
			channels[i].Leaseholder = node.KeyFree
			channels[i].Virtual = true
		} else if ch.LocalKey != 0 {
			channels[i].LocalKey = 0
		}
	}
	return nil
}

// resetStoredKeys resets each channel whose key exists to its stored record. Only a
// calculated channel keeps a key at this point. A stored key is an error unless the
// create retrieves channels that exist. A calculated channel whose key is not stored
// loses its key and index, so the create allocates new ones.
func (w Writer) resetStoredKeys(
	ctx context.Context,
	channels []Channel,
	opts createOptions,
) (set.Set[int], error) {
	var reset set.Set[int]
	keys := KeysFromChannels(channels)
	keyed := lo.Filter(keys, func(k Key, _ int) bool { return k.LocalKey() != 0 })
	if len(keyed) == 0 {
		return nil, nil
	}
	var stored []Channel
	if err := w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](keyed...)).
		SkipMissingKeys().
		Entries(&stored).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	keyPositions := positions(keys)
	for _, c := range stored {
		if !opts.retrieveIfNameExists {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"%s %s already exists",
				tableName,
				c.Key(),
			)
		}
		at := keyPositions[c.Key()][0]
		channels[at] = c
		reset = addPosition(reset, at)
	}
	for i, k := range keys {
		if k.LocalKey() != 0 && !reset.Contains(i) {
			channels[i].LocalKey, channels[i].LocalIndex = 0, 0
		}
	}
	return reset, nil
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

// resetStoredNames resets each channel whose name exists to its stored record. Of
// channels in two folders with the name, it takes the one with the highest key, which a
// v0.62 Core retrieved.
func (w Writer) resetStoredNames(
	ctx context.Context,
	channels []Channel,
	reset set.Set[int],
) (set.Set[int], error) {
	names := normalizeNames(Names(channels))
	var existing []Channel
	if err := w.svc.NewRetrieve().
		Where(MatchNames(names...)).
		Entries(&existing).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	last := make(map[string]Channel, len(existing))
	for _, e := range existing {
		if prev, ok := last[e.Name]; !ok || e.Key() > prev.Key() {
			last[e.Name] = e
		}
	}
	at := positions(names)
	for name, e := range last {
		if i := at[name][0]; !reset.Contains(i) {
			channels[i] = e
			reset = addPosition(reset, i)
		}
	}
	return reset, nil
}

// synthesizeIndexes returns a new index channel for each calculated channel without an
// index, the positions in channels of the calculated channels that need one, and the
// position of the calculated channel of each new index channel.
func synthesizeIndexes(channels []Channel) ([]Channel, []int, []int, error) {
	indexChannels := make([]Channel, 0, len(channels))
	calcNeedingIndex := make([]int, 0)
	var owners []int
	batchPositionByName := make(map[string]int, len(channels))
	for i, ch := range channels {
		batchPositionByName[ch.Name] = i
	}
	for i, ch := range channels {
		if !ch.IsCalculated() || ch.LocalIndex != 0 {
			continue
		}
		indexName := ch.Name + calculatedIndexNameSuffix
		if bi, inBatch := batchPositionByName[indexName]; inBatch {
			// An in-batch channel can only serve as the index if it satisfies the same
			// predicate as an adopted existing index. Adopting a host-leased or
			// persisted index would graft its LocalKey into the calculated channel's
			// free keyspace, producing an index key that resolves to the wrong channel.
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

// isFreeIndex reports whether ch can serve as the index of a calculated channel.
func isFreeIndex(ch Channel) bool {
	return ch.IsIndex && ch.Virtual && ch.Leaseholder == node.KeyFree &&
		ch.DataType == telem.TimestampT
}

// adoptIndexes resolves the names of indexChannels against existing channels. A
// compatible index, such as one left behind by a deleted calculated channel, replaces
// its entry in indexChannels instead of a duplicate name. An incompatible channel is a
// validation error. adoptIndexes returns the position in indexChannels of each adopted
// index to move to the group of its new calculated channel.
func (w Writer) adoptIndexes(
	ctx context.Context,
	indexChannels []Channel,
) (map[int]*group.Key, error) {
	regroup := make(map[int]*group.Key)
	if len(indexChannels) == 0 {
		return regroup, nil
	}
	indexNames := Names(indexChannels)
	var existing []Channel
	if err := w.svc.NewRetrieve().
		Where(MatchNames(indexNames...)).
		Entries(&existing).
		Exec(ctx, w.tx); err != nil && !errors.Is(err, query.ErrNotFound) {
		return nil, err
	}
	namePositions := positions(indexNames)
	for _, ex := range existing {
		idx := namePositions[ex.Name][0]
		if isFreeIndex(ex) {
			if g := indexChannels[idx].Group; !sameGroup(ex.Group, g) {
				regroup[idx] = g
			}
			indexChannels[idx] = ex
			continue
		}
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"channel %q already exists and cannot serve as the index for a calculated channel",
			ex.Name,
		)
	}
	adopted := set.New[Key]()
	for idx := range regroup {
		adopted.Add(indexChannels[idx].Key())
	}
	used, err := w.svc.usedIndexes(ctx, w.tx, adopted, nil)
	if err != nil {
		return nil, err
	}
	for idx, g := range regroup {
		if used.Contains(indexChannels[idx].Key()) {
			delete(regroup, idx)
			continue
		}
		indexChannels[idx].Group = g
	}
	return regroup, nil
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

// linkStoredIndexes persists the index of each stored calculated channel at the
// positions calcNeedingIndex whose index channel was just created. It returns the keys
// of the channels it updates.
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
			Where(gorp.MatchKeys[Key, Channel](ch.Key())).
			Change(func(_ gorp.Context, c Channel) Channel {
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
		if ch.Virtual || ch.IsCalculated() {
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
	if err := w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](keys...)).
		Entries(&stored).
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

	linkCalculatedIndexes(channels, toCreate)

	externalCreatedKeys := make(Keys, 0, len(toCreate))
	for _, ch := range toCreate {
		if opts.limited(ch) {
			externalCreatedKeys = append(externalCreatedKeys, ch.Key())
		}
	}
	// A data channel's index must exist before the data channel is written.
	slices.SortStableFunc(toCreate, indexesFirst)
	if err := w.svc.table.NewCreate().
		Exclusive().
		Entries(&toCreate).
		Exec(ctx, w.tx); err != nil {
		// A request repeats no name (validateRepeatedNames), so the name of a clash
		// sits at one position.
		return nameTaken(err, Names(channels), requested)
	}
	gorp.BeforeCommit(w.tx, func(ctx context.Context) error {
		stored := channel.ToStorage(allocated)
		if err := w.svc.cfg.TS.CreateChannel(ctx, stored...); err != nil {
			return err
		}
		w.svc.mu.Lock()
		w.svc.mu.externalNonVirtualSet.Insert(externalCreatedKeys...)
		w.svc.mu.Unlock()
		return nil
	})
	gorp.AfterEnd(w.tx, func(committed bool) {
		if committed {
			return
		}
		w.svc.mu.Lock()
		w.svc.mu.externalNonVirtualSet.Remove(externalCreatedKeys...)
		w.svc.mu.Unlock()
	})
	return nil
}

// refuseTakenNames refuses a channel at newIndices in channels whose name another
// channel holds, before any key is allocated, so that the create uses no key. It
// returns the error that the name index returns at commit, which stays the rule for
// every write path.
func (w Writer) refuseTakenNames(
	ctx context.Context,
	channels []Channel,
	requested []int,
	newIndices []int,
) error {
	if len(newIndices) == 0 {
		return nil
	}
	names := make([]string, len(newIndices))
	for j, i := range newIndices {
		names[j] = channels[i].Name
	}
	var holders []Channel
	if err := w.svc.table.NewRetrieve().
		Where(w.svc.names.Filter(names...)).
		Entries(&holders).
		Exec(ctx, w.tx); err != nil || len(holders) == 0 {
		return err
	}
	taken := make(map[string]Key, len(holders))
	for _, h := range holders {
		taken[normalizeName(h.Name)] = h.Key()
	}
	for _, i := range newIndices {
		if k, ok := taken[channels[i].Name]; ok {
			return nameTaken(gorp.UniqueError{
				Space:  nameSpace,
				Holder: gorp.NewTarget(tableName, k),
				Value:  channels[i].Name,
			}, Names(channels), requested)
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

// linkCalculatedIndexes links each calculated channel without an index in channels and
// toCreate to its index channel in channels, by setting the LocalIndex of the
// calculated channel to the LocalKey of the index.
func linkCalculatedIndexes(channels, toCreate []Channel) {
	indexKeyByName := make(map[string]LocalKey, len(channels))
	for _, ch := range channels {
		if ch.IsIndex {
			indexKeyByName[ch.Name] = ch.LocalKey
		}
	}
	link := func(chs []Channel) {
		for i := range chs {
			if !chs[i].IsCalculated() || chs[i].LocalIndex != 0 {
				continue
			}
			if k, ok := indexKeyByName[chs[i].Name+calculatedIndexNameSuffix]; ok {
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

// validateRepeatedNames rejects a request that names one channel name twice.
func validateRepeatedNames(names []string) error {
	namesSeen := make(set.Set[string], len(names))
	for i, name := range names {
		if namesSeen.Contains(name) {
			return validate.PathedError(
				errors.Wrapf(
					validate.ErrValidation,
					"duplicate channel name '%s' in request",
					name,
				),
				fmt.Sprintf("[%d].name", i),
			)
		}
		namesSeen.Add(name)
	}
	return nil
}

// nameTaken returns err as a validation error at the request position of the name that
// clashes when err is a clash of the name index or of sibling names, and returns err
// unchanged otherwise. requested holds the request position of each name in names, or
// is nil when they match. errors.As finds the gorp.UniqueError of the clash in the
// error.
func nameTaken(err error, names []string, requested []int) error {
	var clash gorp.UniqueError
	if !errors.As(err, &clash) {
		return err
	}
	var name string
	switch v := clash.Value.(type) {
	case string:
		name = v
	case group.Sibling:
		name = v.Name
	default:
		return err
	}
	i := slices.Index(names, name)
	if i < 0 {
		return err
	}
	if requested != nil {
		i = requested[i]
	}
	at := strconv.Itoa(i)
	if clash.Space != nameSpace {
		return validate.PathedError(group.SiblingError(err), at)
	}
	return validate.PathedError(
		validate.WithCause(err, "channel with name '%v' already exists", name),
		at, "name",
	)
}

// nameExists returns the validation error of a request that gives the channel at
// position i a name that another channel holds.
func nameExists(name string, i int) error {
	return validate.PathedError(
		errors.Wrapf(
			validate.ErrValidation,
			"channel with name '%v' already exists",
			name,
		),
		strconv.Itoa(i),
		"name",
	)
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
	// The closures capture one value, so the delete allocates once for both lists.
	var found struct{ claimed, calculated Keys }
	if err := del.
		Where(gorp.MatchKeys[Key, Channel](keys...)).
		Guard(func(_ gorp.Context, c Channel) error {
			if !c.Key().Free() {
				found.claimed = append(found.claimed, c.Key())
			}
			if c.IsCalculated() {
				found.calculated = append(found.calculated, c.Key())
			}
			return nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.stampExpressions(found.calculated...)
	if err := w.clearLimitStatus(ctx); err != nil {
		return err
	}
	pending := PendingDrop{Key: uuid.New(), Keys: found.claimed}
	var release func()
	if len(found.claimed) > 0 {
		if err := w.svc.pendingDrops.NewCreate().
			Entry(&pending).
			Exec(ctx, w.tx); err != nil {
			return err
		}
		// The commit claims the stored and leased virtual channels, so a refused delete
		// holds nothing.
		gorp.BeforeCommit(w.tx, func(context.Context) error {
			var err error
			release, err = w.svc.cfg.Framer.ClaimDelete(found.claimed)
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
		if release != nil {
			// A hook must not commit, so the storage delete runs on the drops worker.
			w.svc.drops.push(ctx, pending, release)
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
	if err := validateRepeatedNames(names); err != nil {
		return err
	}
	if err := w.checkChainedRenames(ctx, keys, names); err != nil {
		return err
	}
	at := make(map[Key]int, len(keys))
	for i, key := range keys {
		at[key] = i
	}
	if err := w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, Channel](keys...)).
		ChangeErr(func(_ gorp.Context, c Channel) (Channel, error) {
			i := at[c.Key()]
			next := names[i]
			if err := w.checkRename(c, next, allowBuiltin); err != nil {
				return Channel{}, validate.PathedError(err, strconv.Itoa(i))
			}
			c.Name = next
			return c, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nameTaken(err, names, nil)
	}
	return nil
}

// checkRename returns a validation error when c cannot take the name next. It checks
// only the name, so a rename keeps each other field that a newer rule refuses. A stored
// name that the rule refuses stays writable while a rename keeps it, in any normal
// form.
func (w Writer) checkRename(c Channel, next string, allowBuiltin bool) error {
	if !allowBuiltin && w.svc.IsBuiltin(c.Key()) {
		return errors.Wrapf(
			validate.ErrValidation,
			"can't rename built-in channel %q",
			c.Name,
		)
	}
	v := validate.New("Channel")
	if v.NotEmptyString("name", next) {
		return v.Error()
	}
	if next == normalizeName(c.Name) {
		return nil
	}
	return validate.PathedError(checkNameRule(next, *w.svc.cfg.ValidateNames), "name")
}

// checkChainedRenames refuses a rename of a channel to the name that another channel of
// the same request holds now. The rename writes one channel at a time, so without it
// the outcome would depend on which channel has the lower key.
func (w Writer) checkChainedRenames(
	ctx context.Context,
	keys Keys,
	names []string,
) error {
	var renamed []Channel
	if err := w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](keys...)).
		Entries(&renamed).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	held := make(map[string]Key, len(renamed))
	for _, c := range renamed {
		held[normalizeName(c.Name)] = c.Key()
	}
	for i, name := range names {
		if k, ok := held[name]; ok && k != keys[i] {
			return nameExists(name, i)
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
