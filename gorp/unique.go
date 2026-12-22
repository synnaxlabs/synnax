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
}

// Error implements error.
func (e UniqueError) Error() string {
	return fmt.Sprintf(
		"[gorp] - %s %s already holds %v in %s",
		e.Holder.Table,
		e.Holder.Key,
		e.Value,
		e.Space,
	)
}

// Unwrap returns query.ErrUniqueViolation.
func (e UniqueError) Unwrap() error { return query.ErrUniqueViolation }

// UniqueIndex is an in-memory index that refuses a write of a value that another entry
// of its space holds. Every UniqueIndex of one space on a DB shares one set of values,
// across tables. Construct via NewUniqueIndex and register on a Table through
// TableConfig.Indexes.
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

// Name implements Index.
func (u *UniqueIndex[K, E, V]) Name() string { return u.name }

func (u *UniqueIndex[K, E, V]) populate() (func(E), func(error)) {
	insert, finish := u.store.Populate()
	return func(entry E) {
			if v, ok := u.value(entry); ok {
				insert(entry.GorpKey(), v)
			}
		},
		func(err error) { finish(populateErr(u.name, err)) }
}

func (u *UniqueIndex[K, E, V]) stageSet(tx Tx, entry E) {
	if v, ok := u.value(entry); ok {
		u.store.Stage(tx.txIdentity(), entry.GorpKey(), v)
		return
	}
	u.store.StageDelete(tx.txIdentity(), entry.GorpKey())
}

func (u *UniqueIndex[K, E, V]) stageDelete(tx Tx, key K) {
	u.store.StageDelete(tx.txIdentity(), key)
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
	if err != nil || (holds && held == v) {
		return err
	}
	if other, found, err := u.store.Holder(scope, v, &k); err != nil || found {
		return u.clash(NewTarget(u.table, other), v, err)
	}
	for _, m := range *u.members.members.Load() {
		if m == uniqueMember[V](u) {
			continue
		}
		if holder, found, err := m.holder(ctx, scope, v); err != nil || found {
			return u.clash(holder, v, err)
		}
	}
	return nil
}

// Holder returns the entry of any table of the space of u that holds v as storage holds
// it in snap, and false when none does. Like FilterFunc, it sees the changes staged
// against snap and each commit in flight, and reads each entry to check its value. It
// waits for every index of the space to populate.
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
	return u.store.Holder(tx.txIdentity(), v, nil)
}

// Taken returns the entry of any table of the space of u that holds v in tx, with the
// changes that tx staged, and false when none does. For a snapshot, it answers from the
// latest committed state. It asks what the check of a write
// asks, so the indexes alone answer, and a miss allocates nothing. Taken waits for each
// index of the space to populate, and fails when one failed to.
func (u *UniqueIndex[K, E, V]) Taken(
	ctx context.Context,
	tx Snapshot,
	v V,
) (Target, bool, error) {
	scope := tx.txIdentity()
	for _, m := range *u.members.members.Load() {
		if holder, found, err := m.holder(ctx, scope, v); err != nil || found {
			return holder, found, err
		}
	}
	return Target{}, false, nil
}

// Filter returns a Filter that matches the entries of the table of u whose value is one
// of values. A match is what storage holds, as with FilterFunc.
func (u *UniqueIndex[K, E, V]) Filter(values ...V) Filter[K, E] {
	return indexFilter[K, E](u.store, u.holds, values)
}

// FilterFunc returns a Filter that matches the entries of the table of u whose value is
// one of the values that f returns when the query runs. A match is what storage holds:
// the filter probes u for the keys of the values, with the changes staged against the
// query's snapshot and the keys of each commit in flight, and checks the value of each
// entry that the query decodes with the value function of u. When u failed to
// populate, the filter checks every entry.
func (u *UniqueIndex[K, E, V]) FilterFunc(
	f func(ctx Context) ([]V, error),
) Filter[K, E] {
	return indexFilterFunc[K, E, V](u, f)
}

// readSide implements funcIndex.
func (u *UniqueIndex[K, E, V]) readSide() indexStore[K, V] { return u.store }

// holds reports whether e holds a value that in accepts.
func (u *UniqueIndex[K, E, V]) holds(e E, in func(V) bool) bool {
	v, ok := u.value(e)
	return ok && in(v)
}

// clash returns err, or else the UniqueError for holder and v.
func (u *UniqueIndex[K, E, V]) clash(holder Target, v V, err error) error {
	if err != nil {
		return err
	}
	return UniqueError{Space: u.space, Holder: holder, Value: v}
}

// release stages, in tx, the removal of the values of the entries with the text keys
// keys.
func (u *UniqueIndex[K, E, V]) release(tx Tx, keys []string) error {
	for _, text := range keys {
		k, err := key.Parse[K](text)
		if err != nil {
			return err
		}
		u.store.StageDelete(tx.txIdentity(), k)
	}
	return nil
}

// holder implements uniqueMember.
func (u *UniqueIndex[K, E, V]) holder(
	ctx context.Context,
	scope *txState,
	v V,
) (Target, bool, error) {
	if err := u.store.Wait(ctx); err != nil {
		return Target{}, false, err
	}
	k, found, err := u.store.Holder(scope, v, nil)
	if err != nil || !found {
		return Target{}, false, err
	}
	return NewTarget(u.table, k), true, nil
}

// stored implements uniqueMember. It reads the entries with the keys that the index
// maps to v, with no query and no binding, since it returns only a key.
func (u *UniqueIndex[K, E, V]) stored(
	ctx context.Context,
	snap Snapshot,
	v V,
) (Target, bool, error) {
	keys, err := probe(ctx, u.store, snap, []V{v})
	if err != nil {
		if errors.Is(err, ErrIndexInvalid) {
			return u.scanStored(ctx, snap, v)
		}
		return Target{}, false, err
	}
	if len(keys) == 0 {
		return Target{}, false, nil
	}
	var (
		gorpCtx = newContext(ctx, snap)
		all     Filter[K, E]
		s       = sink[K, E]{reader: wrapReader[K, E](snap, u.prefix)}
	)
	for _, k := range keys {
		found, _, err := all.read(gorpCtx, k, nil, &s)
		if err != nil {
			return Target{}, false, err
		}
		// A commit in flight can fail, so its key need not hold v.
		if !found {
			continue
		}
		if held, ok := u.value(s.cur); ok && held == v {
			return NewTarget(u.table, k), true, nil
		}
	}
	return Target{}, false, nil
}

// scanStored is stored for an index that failed to populate: it checks every entry.
func (u *UniqueIndex[K, E, V]) scanStored(
	ctx context.Context,
	snap Snapshot,
	v V,
) (Target, bool, error) {
	var held []E
	r := NewRetrieve[K, E]()
	r.keyPrefix = u.prefix
	if err := r.
		Where(u.FilterFunc(func(Context) ([]V, error) { return []V{v}, nil })).
		Entries(&held).
		Exec(ctx, snap); err != nil || len(held) == 0 {
		return Target{}, false, err
	}
	return NewTarget(u.table, held[0].GorpKey()), true, nil
}

// spaceName implements checkedIndex.
func (u *UniqueIndex[K, E, V]) spaceName() string { return u.space }

// canJoin implements checkedIndex.
func (u *UniqueIndex[K, E, V]) canJoin(r *registry) error {
	if found, ok := r.spaces[u.space]; ok {
		if _, ok = found.(*uniqueSpace[V]); !ok {
			return errors.Newf(
				"[gorp] - space %q holds values of another type than %T",
				u.space,
				*new(V),
			)
		}
	}
	return nil
}

// join implements checkedIndex.
func (u *UniqueIndex[K, E, V]) join(r *registry, table string, prefix []byte) {
	space, ok := r.spaces[u.space].(*uniqueSpace[V])
	if !ok {
		space = &uniqueSpace[V]{}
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
	// holder returns an entry that holds v, with the changes of scope applied.
	holder(ctx context.Context, scope *txState, v V) (Target, bool, error)
	// stored returns the entry of the table of the index that holds v as storage holds
	// it in snap.
	stored(ctx context.Context, snap Snapshot, v V) (Target, bool, error)
}

// uniqueSpace is the set of UniqueIndexes of one space on a DB.
type uniqueSpace[V comparable] struct {
	// members holds the indexes of the space. A change replaces the slice under the
	// lock of the registry, so a check reads it with no lock.
	members atomic.Pointer[[]uniqueMember[V]]
}
