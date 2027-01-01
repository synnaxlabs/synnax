// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp/internal/index"
	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// UniqueError is the error of a write whose value another entry of the same space
// holds. It wraps query.ErrUniqueViolation.
type UniqueError struct {
	// Space is the space of the unique index.
	Space string
	// Holder is the entry that holds the value.
	Holder Target
	// Value is the value that clashed.
	Value any
	// Held is the value that Holder holds: Value, or for a value with an owner (Owned),
	// the same value with another owner or none. A folded index can give the folded
	// form of it, since that is what it keeps.
	Held any
}

// Error implements error.
func (e UniqueError) Error() string {
	return fmt.Sprintf(
		"[gorp] - %s %s already holds %v in %s",
		e.Holder.Table,
		e.Holder.Key,
		e.Held,
		e.Space,
	)
}

// Unwrap returns query.ErrUniqueViolation.
func (e UniqueError) Unwrap() error { return query.ErrUniqueViolation }

// Owned is a value of a UniqueIndex that an owner can hold. A value with no owner
// clashes with the same value of every owner, and two owners can each hold it.
type Owned[V any] interface {
	comparable
	// Unowned returns the value without its owner, and false when it has none.
	Unowned() (V, bool)
}

// UniqueIndex is an in-memory index that refuses a write of a value that another entry
// of its space holds. Every UniqueIndex of one space on a DB shares one set of values,
// across tables. Construct via NewUniqueIndex or NewOwnedUniqueIndex and register on a
// Table through TableConfig.Indexes.
//
// Every write of an entry through the Table checks its value: a Create, an Update, and
// the detach of a delete. A write that keeps the value its entry holds passes, so an
// entry with a duplicate value from before the index stays writable. A Writer outside
// the Table and NewUncheckedWriter check nothing. The check waits for every index of
// the space to populate, and fails when one failed to.
type UniqueIndex[K Key, E Entry[K], V comparable] struct {
	name  string
	space string
	// value returns the value of an entry, and false when the entry holds none.
	value func(e E) (V, bool)
	store *index.Lookup[*txState, K, V]
	// unowned is Owned.Unowned, or nil when the values have no owners.
	unowned func(v V) (V, bool)
	// owned maps each value that an owner holds, without its owner, to the entries that
	// hold it. It is nil when the values have no owners.
	owned *index.Lookup[*txState, K, V]
	// fold returns the form of a value that the index compares, or is nil when the
	// index compares the value itself. store and owned hold values in this form.
	fold func(v V) V
	// members is the space of the index on the DB of its table, and table is the name
	// of that table. Both are set when the index joins its space. joined is true from
	// then until the index leaves.
	members *uniqueSpace[V]
	table   string
	// prefix is the key prefix of the entries of the table, set when the index joins.
	prefix []byte
	joined bool
}

// NewUniqueIndex constructs a UniqueIndex named name in the space named space. value
// returns the value of an entry, or false to exempt the entry. Every index of a space
// must have the same value type V, and a table can have at most one index in a space.
// value reads the stored entry and must not change it.
func NewUniqueIndex[K Key, E Entry[K], V comparable](
	name string,
	space string,
	value func(e E) (V, bool),
) *UniqueIndex[K, E, V] {
	return &UniqueIndex[K, E, V]{
		name:  name,
		space: space,
		value: value,
		store: index.NewLookup[*txState, K, V](index.DefaultRetained),
	}
}

// NewOwnedUniqueIndex constructs a UniqueIndex, as NewUniqueIndex does, for values that
// an owner can hold. Every index of the space must come from NewOwnedUniqueIndex.
func NewOwnedUniqueIndex[K Key, E Entry[K], V Owned[V]](
	name string,
	space string,
	value func(e E) (V, bool),
) *UniqueIndex[K, E, V] {
	u := NewUniqueIndex(name, space, value)
	u.unowned = V.Unowned
	u.owned = index.NewLookup[*txState, K, V](index.DefaultRetained)
	return u
}

// NewFoldedUniqueIndex constructs a UniqueIndex, as NewOwnedUniqueIndex does, that
// takes two values as one when fold returns the same for both, such as two texts that
// differ only in case. Each lookup folds the value that it gets too. Every index of the
// space must come from NewFoldedUniqueIndex, with the same fold, and fold must keep the
// owner of a value.
func NewFoldedUniqueIndex[K Key, E Entry[K], V Owned[V]](
	name string,
	space string,
	value func(e E) (V, bool),
	fold func(v V) V,
) *UniqueIndex[K, E, V] {
	u := NewOwnedUniqueIndex(name, space, value)
	u.fold = fold
	return u
}

// folded returns v in the form that u compares.
func (u *UniqueIndex[K, E, V]) folded(v V) V {
	if u.fold == nil {
		return v
	}
	return u.fold(v)
}

// foldedValue returns the value of e in the form that u compares, and false when e
// holds none.
func (u *UniqueIndex[K, E, V]) foldedValue(e E) (V, bool) {
	v, ok := u.value(e)
	if !ok {
		return v, false
	}
	return u.folded(v), true
}

// Name implements Index.
func (u *UniqueIndex[K, E, V]) Name() string { return u.name }

func (u *UniqueIndex[K, E, V]) populate() (func(E), func(error)) {
	insert, finish := u.store.Populate()
	if u.owned == nil {
		return func(entry E) {
				if v, ok := u.foldedValue(entry); ok {
					insert(entry.GorpKey(), v)
				}
			},
			func(err error) { finish(populateErr(u.name, err)) }
	}
	insertOwned, finishOwned := u.owned.Populate()
	return func(entry E) {
			v, ok := u.foldedValue(entry)
			if !ok {
				return
			}
			insert(entry.GorpKey(), v)
			if shared, owned := u.unowned(v); owned {
				insertOwned(entry.GorpKey(), shared)
			}
		},
		func(err error) {
			err = populateErr(u.name, err)
			finish(err)
			finishOwned(err)
		}
}

func (u *UniqueIndex[K, E, V]) stageSet(tx Tx, entry E) {
	v, ok := u.foldedValue(entry)
	if !ok {
		u.stageDelete(tx, entry.GorpKey())
		return
	}
	u.store.Stage(tx.txIdentity(), entry.GorpKey(), v)
	if u.owned == nil {
		return
	}
	if shared, owned := u.unowned(v); owned {
		u.owned.Stage(tx.txIdentity(), entry.GorpKey(), shared)
		return
	}
	u.owned.StageDelete(tx.txIdentity(), entry.GorpKey())
}

func (u *UniqueIndex[K, E, V]) stageDelete(tx Tx, key K) {
	u.store.StageDelete(tx.txIdentity(), key)
	if u.owned != nil {
		u.owned.StageDelete(tx.txIdentity(), key)
	}
}

// check implements checkedIndex.
func (u *UniqueIndex[K, E, V]) check(ctx context.Context, tx Tx, e E) error {
	v, ok := u.value(e)
	if !ok {
		return nil
	}
	if err := u.store.Wait(ctx); err != nil {
		return err
	}
	scope := tx.txIdentity()
	k := e.GorpKey()
	held, holds, err := u.store.Value(scope, k)
	if err != nil || (holds && held == u.folded(v)) {
		return err
	}
	if clash, found, err := u.refusing(scope, v, &k); err != nil {
		return err
	} else if found {
		return clash
	}
	for _, m := range *u.members.members.Load() {
		if m == uniqueMember[V](u) {
			continue
		}
		if clash, found, err := m.refuser(ctx, scope, v); err != nil {
			return err
		} else if found {
			return clash
		}
	}
	return nil
}

// refusing returns the error of a write of v that an entry of the table of u refuses,
// with the changes of scope, and false when none does. It passes over the entry with
// the key skip, unless skip is nil.
func (u *UniqueIndex[K, E, V]) refusing(
	scope *txState,
	v V,
	skip *K,
) (UniqueError, bool, error) {
	held := u.folded(v)
	k, found, err := u.store.Holder(scope, held, skip)
	if err == nil && !found && u.unowned != nil {
		if shared, owned := u.unowned(held); owned {
			held = shared
			k, found, err = u.store.Holder(scope, shared, skip)
		} else if k, found, err = u.owned.Holder(scope, held, skip); err == nil && found {
			held, _, err = u.store.Value(scope, k)
		}
	}
	if err != nil || !found {
		return UniqueError{}, false, err
	}
	return u.clash(NewTarget(u.table, k), v, held), true, nil
}

// Holder returns the entry of any table of the space of u that holds v as storage holds
// it in snap, and false when none does. It matches a value with an owner exactly. Like
// FilterFunc, it sees the changes staged against snap and each commit in flight, and
// reads each entry to check its value. It waits for every index of the space to
// populate.
func (u *UniqueIndex[K, E, V]) Holder(
	ctx context.Context,
	snap Snapshot,
	v V,
) (Target, bool, error) {
	for _, m := range *u.members.members.Load() {
		if holder, found, err := m.stored(ctx, snap, v); err != nil || found {
			return holder, found, err
		}
	}
	return Target{}, false, nil
}

// Clashes returns the error of each entry that refuses a write of v by a new entry, as
// snap sees the space of u. For a value with no owner, that is the entry of each owner
// that holds v too. Clashes reads as Holder does.
func (u *UniqueIndex[K, E, V]) Clashes(
	ctx context.Context,
	snap Snapshot,
	v V,
) ([]UniqueError, error) {
	var clashes []UniqueError
	for _, m := range *u.members.members.Load() {
		found, err := m.refusers(ctx, snap, v)
		if err != nil {
			return nil, err
		}
		clashes = append(clashes, found...)
	}
	return clashes, nil
}

// Key returns the key of the entry of the table of u that holds v in tx, with the
// changes that tx staged, and false when none does. A transaction holds the DB's write
// lock, so no commit is in flight and the index alone answers, as the check of a write
// does. A miss allocates nothing. Key waits for u to populate, and fails when it failed
// to.
func (u *UniqueIndex[K, E, V]) Key(ctx context.Context, tx Tx, v V) (K, bool, error) {
	if err := u.store.Wait(ctx); err != nil {
		var none K
		return none, false, err
	}
	return u.store.Holder(tx.txIdentity(), u.folded(v), nil)
}

// Taken returns the error of a write of v by a new entry in tx, with the changes that
// tx staged, and false when no entry refuses the write. It asks what the check of a
// write asks, so the indexes alone answer, and a miss allocates nothing. Taken waits
// for each index of the space to populate, and fails when one failed to.
func (u *UniqueIndex[K, E, V]) Taken(
	ctx context.Context,
	tx Tx,
	v V,
) (UniqueError, bool, error) {
	scope := tx.txIdentity()
	for _, m := range *u.members.members.Load() {
		if clash, found, err := m.refuser(ctx, scope, v); err != nil || found {
			return clash, found, err
		}
	}
	return UniqueError{}, false, nil
}

// Filter returns a Filter that matches the entries of the table of u whose value is one
// of values. A match is what storage holds, as with FilterFunc.
func (u *UniqueIndex[K, E, V]) Filter(values ...V) Filter[K, E] {
	if u.fold != nil {
		values = lo.Map(values, func(v V, _ int) V { return u.fold(v) })
	}
	return indexFilter[K, E](u.store, u.holds, values)
}

// FilterFunc returns a Filter that matches the entries of the table of u whose value is
// one of the values that f returns when the query runs. A match is what storage holds:
// the filter probes u for the keys of the values, with the changes staged against the
// query's snapshot and the keys of each commit in flight, and checks the value of each
// entry that the query decodes with the value function of u.
func (u *UniqueIndex[K, E, V]) FilterFunc(
	f func(ctx Context) ([]V, error),
) Filter[K, E] {
	if u.fold == nil {
		return indexFilterFunc[K, E, V](u, f)
	}
	return indexFilterFunc[K, E, V](u, func(ctx Context) ([]V, error) {
		values, err := f(ctx)
		return lo.Map(values, func(v V, _ int) V { return u.fold(v) }), err
	})
}

// readSide implements funcIndex.
func (u *UniqueIndex[K, E, V]) readSide() indexStore[K, V] { return u.store }

// holds reports whether e holds a value whose folded form in accepts.
func (u *UniqueIndex[K, E, V]) holds(e E, in func(V) bool) bool {
	v, ok := u.foldedValue(e)
	return ok && in(v)
}

// clash returns the UniqueError of a write of v that holder, which holds held, refuses.
func (u *UniqueIndex[K, E, V]) clash(holder Target, v, held V) UniqueError {
	return UniqueError{Space: u.space, Holder: holder, Value: v, Held: held}
}

// release stages, in tx, the removal of the values of the entries with the text keys
// keys.
func (u *UniqueIndex[K, E, V]) release(tx Tx, keys []string) error {
	for _, text := range keys {
		k, err := key.Parse[K](text)
		if err != nil {
			return err
		}
		u.stageDelete(tx, k)
	}
	return nil
}

// refuser implements uniqueMember.
func (u *UniqueIndex[K, E, V]) refuser(
	ctx context.Context,
	scope *txState,
	v V,
) (UniqueError, bool, error) {
	if err := u.store.Wait(ctx); err != nil {
		return UniqueError{}, false, err
	}
	return u.refusing(scope, v, nil)
}

// stored implements uniqueMember.
func (u *UniqueIndex[K, E, V]) stored(
	ctx context.Context,
	snap Snapshot,
	v V,
) (holder Target, found bool, err error) {
	err = u.read(ctx, snap, u.store, u.folded(v), func(t Target, _ V) bool {
		holder, found = t, true
		return false
	})
	return holder, found, err
}

// refusers implements uniqueMember.
func (u *UniqueIndex[K, E, V]) refusers(
	ctx context.Context,
	snap Snapshot,
	v V,
) ([]UniqueError, error) {
	var clashes []UniqueError
	add := func(holder Target, held V) bool {
		clashes = append(clashes, u.clash(holder, v, held))
		return true
	}
	compared := u.folded(v)
	err := u.read(ctx, snap, u.store, compared, add)
	if err != nil || u.unowned == nil {
		return clashes, err
	}
	if shared, owned := u.unowned(compared); owned {
		err = u.read(ctx, snap, u.store, shared, add)
	} else {
		err = u.read(ctx, snap, u.owned, compared, add)
	}
	return clashes, err
}

// read passes yield each entry that from, the store or the owned lookup of u, maps to
// v, a folded value, as storage holds it in snap, with the value that it holds, until
// yield returns false. It reads the entries with no query and no binding, since it
// returns only keys.
func (u *UniqueIndex[K, E, V]) read(
	ctx context.Context,
	snap Snapshot,
	from *index.Lookup[*txState, K, V],
	v V,
	yield func(holder Target, held V) bool,
) error {
	keys, err := probe(ctx, from, snap, []V{v})
	if err != nil || len(keys) == 0 {
		return err
	}
	var (
		gorpCtx = newContext(ctx, snap)
		all     Filter[K, E]
		s       = sink[K, E]{reader: wrapReader[K, E](snap, u.prefix)}
	)
	for _, k := range keys {
		found, _, err := all.read(gorpCtx, k, nil, &s)
		if err != nil {
			return err
		}
		// A commit in flight can fail, so its key need not hold v.
		if !found {
			continue
		}
		held, ok := u.value(s.cur)
		mapped := held
		if ok {
			mapped = u.folded(held)
			if from == u.owned {
				mapped, ok = u.unowned(mapped)
			}
		}
		if ok && mapped == v && !yield(NewTarget(u.table, k), held) {
			return nil
		}
	}
	return nil
}

// spaceName implements checkedIndex.
func (u *UniqueIndex[K, E, V]) spaceName() string { return u.space }

// canJoin implements checkedIndex.
func (u *UniqueIndex[K, E, V]) canJoin(r *registry) error {
	found, ok := r.spaces[u.space]
	if !ok {
		return nil
	}
	space, ok := found.(*uniqueSpace[V])
	if !ok {
		return errors.Newf(
			"[gorp] - space %q holds values of another type than %T",
			u.space,
			*new(V),
		)
	}
	if space.owned != (u.unowned != nil) {
		return errors.Newf(
			"[gorp] - only some indexes of space %q give their values an owner",
			u.space,
		)
	}
	if space.folded != (u.fold != nil) {
		return errors.Newf(
			"[gorp] - only some indexes of space %q fold their values",
			u.space,
		)
	}
	return nil
}

// join implements checkedIndex.
func (u *UniqueIndex[K, E, V]) join(r *registry, table string, prefix []byte) {
	space, ok := r.spaces[u.space].(*uniqueSpace[V])
	if !ok {
		space = &uniqueSpace[V]{owned: u.unowned != nil, folded: u.fold != nil}
		space.members.Store(&[]uniqueMember[V]{})
		r.spaces[u.space] = space
	}
	joined := append(slices.Clone(*space.members.Load()), uniqueMember[V](u))
	space.members.Store(&joined)
	u.members, u.table, u.prefix, u.joined = space, table, prefix, true
}

// leave implements checkedIndex.
func (u *UniqueIndex[K, E, V]) leave(r *registry) {
	if !u.joined {
		return
	}
	kept := slices.DeleteFunc(
		slices.Clone(*u.members.members.Load()),
		func(o uniqueMember[V]) bool { return o == uniqueMember[V](u) },
	)
	if len(kept) == 0 {
		delete(r.spaces, u.space)
	}
	u.members.members.Store(&kept)
	u.joined = false
}

// checkedIndex is an index whose value a write of its Table checks.
type checkedIndex[K Key, E Entry[K]] interface {
	Index[K, E]
	// check returns a UniqueError when another entry of the space holds the value of e
	// in tx, unless the entry of e already holds that value in tx.
	check(ctx context.Context, tx Tx, e E) error
	// release stages, in tx, the removal of the values of the entries with the text
	// keys keys.
	release(tx Tx, keys []string) error
	spaceName() string
	// canJoin reports why the index cannot join its space in r. Call it with the lock
	// of r held.
	canJoin(r *registry) error
	// join adds the index, on the table named table, to its space in r. Call it with
	// the lock of r held, after canJoin.
	join(r *registry, table string, prefix []byte)
	// leave removes the index from its space in r, and drops the space when the index
	// was its last member. Call it with the lock of r held.
	leave(r *registry)
}

// uniqueMember is a UniqueIndex of a space, as other indexes of the space reach it.
type uniqueMember[V comparable] interface {
	// refuser returns the error of a write of v that an entry of the table of the index
	// refuses, with the changes of scope applied, and false when none does.
	refuser(ctx context.Context, scope *txState, v V) (UniqueError, bool, error)
	// stored returns the entry of the table of the index that holds v as storage holds
	// it in snap.
	stored(ctx context.Context, snap Snapshot, v V) (Target, bool, error)
	// refusers returns the error of a write of v for each entry of the table of the
	// index that refuses it, as storage holds the entry in snap.
	refusers(ctx context.Context, snap Snapshot, v V) ([]UniqueError, error)
}

// uniqueSpace is the set of UniqueIndexes of one space on a DB.
type uniqueSpace[V comparable] struct {
	// owned is true when the indexes come from NewOwnedUniqueIndex.
	owned bool
	// folded is true when the indexes come from NewFoldedUniqueIndex.
	folded bool
	// members holds the indexes of the space. A change replaces the slice under the
	// lock of the registry, so a check reads it with no lock.
	members atomic.Pointer[[]uniqueMember[V]]
}
