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
	"cmp"
	"context"
	"math"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp/internal/index"
	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/gorp/internal/keyset"
	"github.com/synnaxlabs/x/errors"
)

// ErrIndexInvalid indicates that a registered secondary index failed to populate. The
// Filter of the index catches this sentinel and falls back to a sequential scan, so
// queries continue to return correct results at scan cost. Direct callers of Get
// receive the sentinel and are responsible for their own fallback.
//
// A populate failure is logged via the table's instrumentation and stays
// sticky for the lifetime of the process: there is no automatic rebuild.
// Operators should investigate the underlying error and restart the affected
// node to retry population.
var ErrIndexInvalid = errors.New("gorp: index failed to populate")

// Index is a registered secondary index on a Table. Implementations are provided by
// Gorp (LookupIndex, SortedIndex, SearchIndex) and constructed via NewLookupIndex,
// NewSortedIndex, and NewSearchIndex. The interface methods are unexported so external
// code cannot substitute custom implementations; callers should use the provided
// generic types.
type Index[K Key, E Entry[K]] interface {
	// Name returns the human-readable name of the index, used in diagnostics.
	Name() string
	// populate returns an insert closure and a finish closure for the
	// populate phase. The caller must invoke insert once for every existing
	// entry in the table and then invoke finish exactly once with the
	// terminal scan error (or nil on success). finish is mandatory:
	// implementations hold a write lock across the populate phase and
	// signal readiness to readers blocked in Filter; skipping finish leaks
	// the lock and deadlocks every blocked reader.
	populate() (func(entry *E), func(error))
	// stageSet records a pending insert or update of entry against tx's
	// per-tx delta, keyed by entry.GorpKey(). Committed index state is
	// not modified until tx commits. When tx has no per-tx identity (a
	// DB used directly), the mutation applies to committed state
	// immediately.
	stageSet(tx Tx, entry *E)
	// stageDelete records a pending deletion of key against tx's per-tx
	// delta. Committed index state is not modified until tx commits.
	// When tx has no per-tx identity, the deletion applies to committed
	// state immediately.
	stageDelete(tx Tx, key K)
}

// indexStore is the read side of the engine behind an index.
type indexStore[K Key, V comparable] interface {
	Wait(ctx context.Context) error
	Get(scope *txState, values ...V) ([]K, error)
	Committing(values ...V) []K
}

// populateErr returns the error that every read of the index named name returns after
// a populate that ended with err.
func populateErr(name string, err error) error {
	if err == nil {
		return nil
	}
	return errors.Wrapf(ErrIndexInvalid, "%q", name)
}

// scopeOf returns the per-tx state of snap, or nil when snap is nil or is not a real
// transaction.
func scopeOf(snap Snapshot) *txState {
	if snap == nil {
		return nil
	}
	return snap.txIdentity()
}

// probe returns the keys that store maps to any of values, with the changes staged
// against snap applied. A read outside a transaction can run after a commit writes and
// before its index changes apply, so probe also includes the keys of each commit in
// flight. Such a commit can fail, so a caller checks each key against storage.
//
// probe waits for store to populate, or for ctx to end.
func probe[K Key, V comparable](
	ctx context.Context,
	store indexStore[K, V],
	snap Snapshot,
	values []V,
) ([]K, error) {
	if err := checkOpen(snap); err != nil {
		return nil, err
	}
	if err := store.Wait(ctx); err != nil {
		return nil, err
	}
	committing := store.Committing(values...)
	keys, err := store.Get(scopeOf(snap), values...)
	if err != nil || len(committing) == 0 {
		return keys, err
	}
	return lo.Uniq(append(keys, committing...)), nil
}

// probeEach returns, at each position of values, the keys that hold that value, as
// probe does for one value, under one wait and one lock of store. It returns nil when
// no key holds any of values.
func probeEach[K Key, V comparable](
	ctx context.Context,
	store *index.Multi[*txState, K, V],
	snap Snapshot,
	values []V,
) ([][]K, error) {
	if err := store.Wait(ctx); err != nil {
		return nil, err
	}
	committing := store.CommittingEach(values)
	keys, err := store.GetEach(scopeOf(snap), values)
	if err != nil || committing == nil {
		return keys, err
	}
	if keys == nil {
		keys = make([][]K, len(values))
	}
	for i := range keys {
		if len(committing[i]) > 0 {
			keys[i] = lo.Uniq(append(keys[i], committing[i]...))
		}
	}
	return keys, nil
}

// indexFilter returns a Filter matching entries that hold any of values. The filter
// resolves its keys through store at Exec time. When store failed to populate, it
// leaves its keys unbounded, so holds checks every entry.
func indexFilter[K Key, E Entry[K], V comparable](
	store indexStore[K, V],
	holds func(e *E, in func(V) bool) bool,
	values []V,
) Filter[K, E] {
	captured := lo.Uniq(values)
	in := index.AnyOf(captured)
	return Filter[K, E]{
		resolve: func(ctx context.Context, snap Snapshot) (resolved[K, E], error) {
			// eval drops the keys of a commit in flight that fails.
			keys, err := probe(ctx, store, snap, captured)
			if errors.Is(err, ErrIndexInvalid) {
				return resolved[K, E]{}, nil
			}
			if err != nil {
				return resolved[K, E]{}, err
			}
			return resolved[K, E]{keys: keyset.Hashed(keys)}, nil
		},
		eval: func(_ Context, e *E, _, _ []byte) (bool, error) {
			return holds(e, in), nil
		},
	}
}

// funcIndex is an index that a FilterFunc probes and checks.
type funcIndex[K Key, E any, V comparable] interface {
	// readSide returns the read side of the engine behind the index.
	readSide() indexStore[K, V]
	// holds reports whether e holds a value that in accepts.
	holds(e *E, in func(V) bool) bool
}

// indexFilterFunc is indexFilter for the values that f returns when the query runs.
// When the index failed to populate, idx checks every entry. idx is a type parameter
// so that a filter allocates only its closure: a method value allocates on each call.
func indexFilterFunc[K Key, E Entry[K], V comparable, I funcIndex[K, E, V]](
	idx I,
	f func(ctx Context) ([]V, error),
) Filter[K, E] {
	return Filter[K, E]{
		resolve: func(ctx context.Context, snap Snapshot) (resolved[K, E], error) {
			values, err := f(newContext(ctx, snap))
			if err != nil {
				return resolved[K, E]{}, err
			}
			values = lo.Uniq(values)
			in := index.AnyOf(values)
			eval := func(_ Context, e *E, _, _ []byte) (bool, error) {
				return idx.holds(e, in), nil
			}
			keys, err := probe(ctx, idx.readSide(), snap, values)
			if errors.Is(err, ErrIndexInvalid) {
				return resolved[K, E]{eval: eval}, nil
			}
			if err != nil {
				return resolved[K, E]{}, err
			}
			return resolved[K, E]{keys: keyset.Hashed(keys), eval: eval}, nil
		},
	}
}

// holdsValue returns a predicate reporting whether in holds the field that extract
// reads.
func holdsValue[E any, V comparable](extract func(e *E) V) func(*E, func(V) bool) bool {
	return func(e *E, in func(V) bool) bool { return in(extract(e)) }
}

// LookupIndex is an in-memory exact-match secondary index on a field of type V
// extracted from entries of type E. Construct via NewLookupIndex and register on a
// Table through TableConfig.Indexes.
type LookupIndex[K Key, E Entry[K], V comparable] struct {
	// name is the human-readable index name, used in diagnostics.
	name string
	// extract reads the indexed field from an entry.
	extract func(e *E) V
	store   *index.Lookup[*txState, K, V]
}

// NewLookupIndex constructs a LookupIndex over a comparable primary key K. The returned
// index is empty; register it on a Table through TableConfig.Indexes to populate it
// from the existing table contents and keep it in sync with future writes. extract
// reads the stored entry and must not change it.
func NewLookupIndex[K Key, E Entry[K], V comparable](
	name string,
	extract func(e *E) V,
) *LookupIndex[K, E, V] {
	return &LookupIndex[K, E, V]{
		name:    name,
		extract: extract,
		store:   index.NewLookup[*txState, K, V](index.DefaultRetained),
	}
}

// Name implements Index.
func (l *LookupIndex[K, E, V]) Name() string { return l.name }

func (l *LookupIndex[K, E, V]) populate() (func(*E), func(error)) {
	insert, finish := l.store.Populate()
	return func(entry *E) { insert((*entry).GorpKey(), l.extract(entry)) },
		func(err error) { finish(populateErr(l.name, err)) }
}

func (l *LookupIndex[K, E, V]) stageSet(tx Tx, entry *E) {
	l.store.Stage(tx.txIdentity(), (*entry).GorpKey(), l.extract(entry))
}

func (l *LookupIndex[K, E, V]) stageDelete(tx Tx, key K) {
	l.store.StageDelete(tx.txIdentity(), key)
}

// Get returns the primary keys of entries whose indexed field matches any of the
// provided values, merging committed index state with any per-tx delta staged against
// snap. Pass a nil snap to read committed state only. Get includes the keys of a commit
// in flight, which can fail, so check each key against storage. The keys come in the
// order of values, and the keys of a commit in flight come last.
//
// Get waits for the index to populate, or for ctx to end. It returns ErrIndexInvalid
// if population failed. The caller owns the returned slice.
func (l *LookupIndex[K, E, V]) Get(
	ctx context.Context,
	snap Snapshot,
	values ...V,
) ([]K, error) {
	return probe(ctx, l.store, snap, values)
}

// Filter returns a Filter[K, E] matching entries whose indexed field is any of values.
// The filter sees read-your-own-writes: an indexed Retrieve inside a write tx that
// created, updated, or deleted an entry observes those pending changes alongside
// committed index state. A Retrieve against a DB used directly returns committed state
// only. A Retrieve that no other filter narrows, with no limit, cursor, or order,
// returns the entries in the order of values.
//
// Filter blocks the Retrieve until the index has finished populating. If population
// fails, the Filter falls back to a sequential scan, so queries continue to return
// correct results at scan cost, in storage order instead of the order of values.
func (l *LookupIndex[K, E, V]) Filter(values ...V) Filter[K, E] {
	return indexFilter[K, E](l.store, holdsValue(l.extract), values)
}

// Bound is one end of a range of values that SortedIndex.FilterRange matches. A nil
// *Bound leaves its end of the range open.
type Bound[V cmp.Ordered] = index.Bound[V]

// SortedIndex is an ordered in-memory index on a value of type V extracted from entries
// of type E. Entries order by value, then by key, so every walk has one total order.
// SortedIndex supports exact-match lookups via Filter (same semantics as LookupIndex)
// and ordered cursor-based pagination via Retrieve.OrderBy.
//
// Read-your-own-writes is scoped to Filter and FilterRange. Ordered cursor iteration
// via Retrieve.OrderBy does NOT reflect uncommitted tx writes; an open write tx that
// staged inserts or deletes will not see those changes during ordered iteration.
type SortedIndex[K Key, E Entry[K], V cmp.Ordered] struct {
	// name is the human-readable index name, used in diagnostics.
	name string
	// extract reads the indexed field from an entry.
	extract func(e *E) V
	store   *index.Sorted[*txState, K, V]
}

// NewSortedIndex constructs a SortedIndex index over the provided extract function. V
// must satisfy cmp.Ordered (any built-in ordered primitive: signed and unsigned
// integers, floats, or strings). extract reads the stored entry and must not change it.
func NewSortedIndex[K Key, E Entry[K], V cmp.Ordered](
	name string,
	extract func(e *E) V,
) *SortedIndex[K, E, V] {
	return &SortedIndex[K, E, V]{
		name:    name,
		extract: extract,
		store:   index.NewSorted[*txState, K, V](key.Order[K](), index.DefaultRetained),
	}
}

// Name implements Index.
func (s *SortedIndex[K, E, V]) Name() string { return s.name }

func (s *SortedIndex[K, E, V]) populate() (func(*E), func(error)) {
	insert, finish := s.store.Populate()
	return func(entry *E) { insert((*entry).GorpKey(), s.extract(entry)) },
		func(err error) { finish(populateErr(s.name, err)) }
}

func (s *SortedIndex[K, E, V]) stageSet(tx Tx, entry *E) {
	s.store.Stage(tx.txIdentity(), (*entry).GorpKey(), s.extract(entry))
}

func (s *SortedIndex[K, E, V]) stageDelete(tx Tx, key K) {
	s.store.StageDelete(tx.txIdentity(), key)
}

// Get returns the primary keys of entries whose indexed field matches any of the
// provided values. See LookupIndex.Get for its contract.
func (s *SortedIndex[K, E, V]) Get(
	ctx context.Context,
	snap Snapshot,
	values ...V,
) ([]K, error) {
	return probe(ctx, s.store, snap, values)
}

// Filter returns an exact-match Filter[K, E] matching entries whose indexed field is
// any of values. Read-your-own-writes semantics and the order of the entries match
// LookupIndex.Filter. Ordered cursor iteration (SortedIndex.Ordered / OrderBy) is not
// covered; only equality Filter.
//
// Filter blocks the Retrieve until the index has finished populating and falls back to
// a sequential scan when populate fails. See LookupIndex.Filter for the
// populate-failure contract.
func (s *SortedIndex[K, E, V]) Filter(values ...V) Filter[K, E] {
	return indexFilter[K, E](s.store, holdsValue(s.extract), values)
}

// FilterRange returns a Filter matching entries whose indexed value lies between lower
// and upper. A nil bound leaves its end of the range open. Read-your-own-writes and the
// populate-failure fallback match Filter.
func (s *SortedIndex[K, E, V]) FilterRange(lower, upper *Bound[V]) Filter[K, E] {
	return Filter[K, E]{
		resolve: func(ctx context.Context, snap Snapshot) (resolved[K, E], error) {
			if err := s.store.Wait(ctx); errors.Is(err, ErrIndexInvalid) {
				return resolved[K, E]{}, nil
			} else if err != nil {
				return resolved[K, E]{}, err
			}
			// eval drops the keys of a commit in flight that fails.
			committing := s.store.CommittingRange(lower, upper)
			keys, err := s.store.Range(scopeOf(snap), lower, upper)
			if err != nil {
				return resolved[K, E]{}, err
			}
			if len(committing) > 0 {
				keys = lo.Uniq(append(keys, committing...))
			}
			return resolved[K, E]{keys: keyset.Hashed(keys)}, nil
		},
		eval: func(_ Context, e *E, _, _ []byte) (bool, error) {
			return index.InRange(s.extract(e), lower, upper), nil
		},
		span: &span[K]{
			count: func(ctx context.Context) (int, error) {
				if err := s.store.Wait(ctx); errors.Is(err, ErrIndexInvalid) {
					return math.MaxInt, nil
				} else if err != nil {
					return 0, err
				}
				return s.store.Count(lower, upper), nil
			},
			keep: func(ctx context.Context, snap Snapshot, keys []K) ([]K, error) {
				if err := s.store.Wait(ctx); errors.Is(err, ErrIndexInvalid) {
					return keys, nil
				} else if err != nil {
					return nil, err
				}
				return s.store.Keep(scopeOf(snap), keys, lower, upper), nil
			},
		},
	}
}
