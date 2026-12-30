// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package gorp exposes a simple, type-safe ORM that wraps a key-value store.
package gorp

import (
	"bytes"
	"context"
	"maps"
	"slices"

	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/types"
)

// rawFilter is a predicate that operates on the raw encoded bytes of an entry
// before it is decoded. The filter receives both the pebble key and the
// encoded value, so callers can filter on key-shaped data without ever
// touching the value (or vice versa). Returning false skips the entry without
// allocating a decoded value. Returning true allows normal decode + filter
// processing.
type rawFilter func(key, value []byte) (bool, error)

// Retrieve is a query that retrieves Entries from the DB.
type Retrieve[K Key, E Entry[K]] struct {
	// entries is the destination binding for matched entries.
	entries Entries[K, E]
	// limit caps the number of returned entries; 0 means unbounded.
	limit int
	// prefix narrows the underlying scan to keys starting with this
	// byte prefix; nil scans the whole table.
	prefix []byte
	// filter is the composed predicate applied to each candidate entry.
	filter Filter[K, E]
	// orderBy drives ordered iteration via a SortedIndex. Nil means
	// keyspace order.
	orderBy OrderQuery[K, E]
	// after starts a keyspace-order query strictly past this key. Nil starts at the
	// first key.
	after *K
	// keyPrefix is the Gorp key prefix for entry type E.
	keyPrefix []byte
	// missingKeysSkipped is true when Exec treats a key with no entry as a non-match.
	missingKeysSkipped bool
	// nilEntries is true when Entries bound a nil slice.
	nilEntries bool
	// owned is true when the query that runs the read keeps no entry after it ends.
	owned bool
}

// NewRetrieve opens a new Retrieve query.
func NewRetrieve[K Key, E Entry[K]]() Retrieve[K, E] {
	return Retrieve[K, E]{}
}

// GetEntries returns the entries binding for the query.
func (r *Retrieve[K, E]) GetEntries() *Entries[K, E] { return &r.entries }

// Where adds the provided filter to the query, ANDing it with any
// existing filter. To restrict by primary key, compose MatchKeys into
// the filter (e.g. r.Where(MatchKeys(1, 2, 3))). To compose with an
// indexed filter, pass it through the same Where call:
// r.Where(idx.Filter(value)).
func (r Retrieve[K, E]) Where(filter Filter[K, E]) Retrieve[K, E] {
	if r.filter.present() {
		filter = And(r.filter, filter)
	}
	r.filter = filter
	return r
}

// HasLimit returns true if a limit was set on the query.
func (r Retrieve[K, E]) HasLimit() bool { return r.limit > 0 }

// IsBareKeys returns true if the filter is exactly Where(MatchKeys(...)), with no eval,
// raw, or resolver filter layered on top.
func (r Retrieve[K, E]) IsBareKeys() bool {
	return r.filter.keys.Bounded() &&
		r.filter.eval == nil &&
		r.filter.raw == nil &&
		r.filter.resolve == nil
}

// HasPrefix returns true if WherePrefix narrowed the query.
func (r Retrieve[K, E]) HasPrefix() bool { return r.prefix != nil }

// HasFilterKeys returns true if the resolved filter is bounded by a primary
// key set — either set directly via Where(MatchKeys(...)) or carried by an
// indexed filter (LookupIndex.Filter / SortedIndex.Filter) whose keys have
// already been resolved. For filters carrying a deferred resolver, this returns false
// until resolveFilter has populated keys.
func (r Retrieve[K, E]) HasFilterKeys() bool { return r.filter.keys.Bounded() }

// GetFilterKeys returns the resolved filter's primary key set, or nil if the
// query is not bounded by keys.
func (r Retrieve[K, E]) GetFilterKeys() []K { return r.filter.keys.Keys() }

// WherePrefix filters entries whose key starts with the given prefix.
func (r Retrieve[K, E]) WherePrefix(prefix []byte) Retrieve[K, E] {
	r.prefix = prefix
	return r
}

// Limit sets the maximum number of results that the query will return, discarding
// any results beyond the limit.
func (r Retrieve[K, E]) Limit(limit int) Retrieve[K, E] {
	r.limit = limit
	return r
}

// SkipMissingKeys makes a key with no entry a non-match, as for every other filter,
// instead of a query.ErrNotFound from Exec. Exists then reports whether any key has an
// entry.
func (r Retrieve[K, E]) SkipMissingKeys() Retrieve[K, E] {
	r.missingKeysSkipped = true
	return r
}

// WhereRaw adds a raw byte filter that runs against each entry's pebble key
// and encoded value before decoding. Returning false skips the entry without
// allocating a decoded value, so a key-shaped predicate can drop most rows
// without paying decode cost. Use in tandem with WherePrefix when the
// keyspace itself can be narrowed.
func (r Retrieve[K, E]) WhereRaw(filter rawFilter) Retrieve[K, E] {
	return r.Where(MatchRaw[K, E](filter))
}

// After starts the query strictly past key in keyspace order, so a page can resume
// after the last key of the previous one. The key need not have an entry. After panics
// on a query with an OrderBy, since an OrderQuery carries its own cursor.
func (r Retrieve[K, E]) After(key K) Retrieve[K, E] {
	if r.hasOrderBy() {
		panic(errCursorWithOrder)
	}
	r.after = &key
	return r
}

// CompareKeys compares a and b in keyspace order, the order in which a query with no
// OrderBy returns entries and in which After resumes. The order of a multi-byte array
// key, such as a UUID, starts at its last byte.
func CompareKeys[K Key](a, b K) int {
	codec := key.NewCodec[K](nil)
	encodedA := bytes.Clone(codec.Encode(a))
	return bytes.Compare(encodedA, codec.Encode(b))
}

const errCursorWithOrder = "gorp: After cannot combine with OrderBy"

// OrderBy walks the results in the order defined by the given OrderQuery,
// typically obtained from SortedIndex.Ordered(dir) (optionally with .After(value, key)
// chained for cursor-based pagination). Combine with Limit for paged walks. OrderBy
// panics on a query with an After.
func (r Retrieve[K, E]) OrderBy(o OrderQuery[K, E]) Retrieve[K, E] {
	if r.after != nil {
		panic(errCursorWithOrder)
	}
	r.orderBy = o
	return r
}

func (r Retrieve[K, E]) hasOrderBy() bool { return r.orderBy != nil }

// Entries binds a slice that Exec fills with results. Repeated calls to Entry or
// Entries will override all previous calls to Entries or Entry. Exec fails when entries
// is nil.
func (r Retrieve[K, E]) Entries(entries *[]E) Retrieve[K, E] {
	r.entries.bindMultiple(entries)
	r.nilEntries = entries == nil
	return r
}

// Entry binds the entry that Exec fills with a result. Repeated calls to Entry or
// Entries will override all previous calls to Entries or Entry. If the query matches
// several entries, entry is set to the last one, or to the first one for a query with
// OrderBy.
func (r Retrieve[K, E]) Entry(entry *E) Retrieve[K, E] {
	r.entries.bindSingle(entry)
	r.nilEntries = false
	return r
}

// keysRequired reports whether every requested key must have an entry: the filter is
// exactly Where(MatchKeys(...)), and SkipMissingKeys is not set.
func (r Retrieve[K, E]) keysRequired() bool {
	return r.IsBareKeys() && !r.missingKeysSkipped
}

// Exec executes the query against the provided snapshot. Through a Tx, it sees the
// writes of the transaction.
//
// When the filter is exactly Where(MatchKeys(...)) and SkipMissingKeys is not set, Exec
// returns query.ErrNotFound, joined with any other error, if a requested key has no
// entry. Otherwise a missing key is a non-match. A query bound to a single entry with
// no result returns query.ErrNotFound for any filter shape. A query that Entries bound
// to a nil slice returns an error wrapping validate.ErrValidation.
func (r Retrieve[K, E]) Exec(ctx context.Context, snap Snapshot) error {
	checkForNilTx("Retriever.Exec", snap)
	if r.nilEntries {
		return errNilEntries[E]()
	}
	if err := r.resolveFilter(ctx, snap); err != nil {
		return err
	}
	if r.hasOrderBy() {
		// A copy, so that only an ordered read moves the query to the heap.
		ordered := r
		return ordered.execOrdered(ctx, snap)
	}
	if r.HasFilterKeys() {
		notFound, err := r.execKeys(ctx, snap)
		if r.keysRequired() && len(notFound) > 0 {
			return errors.Join(err, errors.Wrapf(
				query.ErrNotFound,
				"%s with keys %v not found",
				types.PluralName[E](),
				notFound,
			))
		}
		if err != nil {
			return err
		}
		if r.entries.changes == 0 && r.entries.Bound() && !r.entries.IsMultiple() {
			return errNoMatch[E]()
		}
		return nil
	}
	return r.execFilter(ctx, snap)
}

// resolveFilter materializes the filter's deferred resolver against snap, merging
// committed index state with any per-tx staged mutations. It fails with errTxEnded when
// snap is a transaction that has ended, and does nothing more when the filter has no
// resolver.
func (r *Retrieve[K, E]) resolveFilter(ctx context.Context, snap Snapshot) error {
	if err := checkOpen(snap); err != nil {
		return err
	}
	if r.filter.resolve == nil {
		return nil
	}
	return r.filter.bind(r.filter.resolve(ctx, snap, nil))
}

// Exists returns true if any record passes the filter. When every requested key must
// have an entry (see SkipMissingKeys), it returns true only if every key exists. A
// query with only bare keys does not decode the entries, so it is correct for any
// stored shape of E.
func (r Retrieve[K, E]) Exists(ctx context.Context, snap Snapshot) (bool, error) {
	checkForNilTx("Retriever.Exists", snap)
	if err := r.resolveFilter(ctx, snap); err != nil {
		return false, err
	}
	if r.HasFilterKeys() {
		return r.existsByKeys(ctx, snap)
	}
	r.entries = Entries[K, E]{}
	r.limit = 1
	if err := r.execFilter(ctx, snap); err != nil {
		return false, err
	}
	return r.entries.changes > 0, nil
}

// existsByKeys is Exists for a query with filter keys.
func (r Retrieve[K, E]) existsByKeys(ctx context.Context, snap Snapshot) (bool, error) {
	keys := r.filter.keys.Keys()
	if r.after != nil {
		keys = storageOrder(keys, r.after)
	}
	if len(keys) == 0 {
		return false, nil
	}
	if r.IsBareKeys() && r.prefix == nil {
		return r.keysExist(snap, keys)
	}
	r.entries = Entries[K, E]{}
	if _, err := r.execKeys(ctx, snap); err != nil {
		return false, err
	}
	if r.keysRequired() {
		return r.entries.changes == len(keys), nil
	}
	return r.entries.changes > 0, nil
}

func (r Retrieve[K, E]) keysExist(snap Snapshot, keys []K) (bool, error) {
	reader := wrapReader[K, E](snap, r.keyPrefix)
	found := 0
	for _, k := range keys {
		ok, err := reader.has(k)
		if err != nil {
			return false, err
		}
		if ok {
			found++
		}
	}
	if r.keysRequired() {
		return found == len(keys), nil
	}
	return found > 0, nil
}

// Count returns the number of records matching the query.
func (r Retrieve[K, E]) Count(
	ctx context.Context,
	snap Snapshot,
) (count int, err error) {
	checkForNilTx("Retriever.Count", snap)
	if err := r.resolveFilter(ctx, snap); err != nil {
		return 0, err
	}
	if r.HasFilterKeys() {
		r.entries = Entries[K, E]{}
		if _, err := r.execKeys(ctx, snap); err != nil {
			return 0, err
		}
		return r.entries.changes, nil
	}
	return r.countScan(ctx, snap)
}

// countScan counts the matching records by iterating over every entry in the table.
func (r Retrieve[K, E]) countScan(
	ctx context.Context,
	snap Snapshot,
) (count int, err error) {
	reader := wrapReader[K, E](snap, r.keyPrefix)
	iter, err := reader.OpenIterator(
		IterOptions{prefix: r.prefix, after: r.encodedAfter()},
	)
	if err != nil {
		return 0, err
	}
	defer func() {
		err = errors.Combine(err, iter.Close())
	}()
	var (
		gorpCtx = newContext(ctx, snap)
		s       sink[K, E]
	)
	s.bind(&Entries[K, E]{}, false)
	for iter.First(); iter.Valid(); iter.Next() {
		rawKey := iter.Key()
		rawValue := iter.Iterator.Value()
		rawMatched, rErr := r.filter.matchRaw(rawKey, rawValue)
		if rErr != nil {
			return 0, rErr
		}
		if !rawMatched {
			continue
		}
		v, dErr := s.decode(reader.snap, rawValue)
		if dErr != nil {
			return 0, dErr
		}
		match, fErr := r.match(gorpCtx, v, rawKey, rawValue)
		if fErr != nil {
			return 0, fErr
		}
		if match {
			count++
		}
	}
	return count, err
}

// match runs the filter's predicates against a decoded entry and its stored key and
// value. Returns true if no filter is set.
func (r *Retrieve[K, E]) match(ctx Context, e E, key, value []byte) (bool, error) {
	if r.filter.keys.Bounded() && !r.filter.keys.Contains(e.GorpKey()) {
		return false, nil
	}
	return r.filter.matchEval(ctx, e, key, value)
}

// matchEval is match for an entry that the filter's keys contain.
func (f *Filter[K, E]) matchEval(ctx Context, e E, key, value []byte) (bool, error) {
	if f.eval == nil {
		return true, nil
	}
	return f.eval(ctx, e, key, value)
}

// read decodes the entry at k into s, with the reader of s. It reports whether k has an
// entry, and whether that entry passes the raw and eval filters. It does not check the
// filter's keys. It decodes only an entry whose key starts with prefix and that passes
// the raw filter.
func (f *Filter[K, E]) read(
	ctx Context,
	k K,
	prefix []byte,
	s *sink[K, E],
) (found, match bool, err error) {
	encoded := s.reader.keyCodec.Encode(k)
	value, closer, err := s.reader.snap.Get(encoded)
	if err != nil {
		if errors.Is(err, query.ErrNotFound) {
			err = nil
		}
		return false, false, err
	}
	match = s.reader.keyCodec.HasPrefix(k, prefix)
	if match {
		match, err = f.matchRaw(encoded, value)
	}
	if match && err == nil {
		if s.direct {
			// Nothing can reject the entry, so it needs no check after the decode.
			err = s.reader.snap.Decode(value, s.values.next())
		} else {
			var e E
			if e, err = s.decode(s.reader.snap, value); err == nil {
				match, err = f.matchEval(ctx, e, encoded, value)
			}
		}
	}
	if err = errors.Combine(err, closer.Close()); err != nil {
		return false, false, err
	}
	return true, match, nil
}

// matchRaw runs the filter's raw-byte pre-screen against key/value.
// Returns true (don't skip) when no raw filter is set.
func (f *Filter[K, E]) matchRaw(key, value []byte) (bool, error) {
	if f.raw == nil {
		return true, nil
	}
	return f.raw(key, value)
}

// execKeys fetches and matches each candidate key in turn. Returns the
// keys that were not found in the underlying KV store; the caller
// decides whether to surface that as query.ErrNotFound. Unless the filter
// is bare keys, execKeys stops at the limit, so it reports only the keys
// it fetched.
func (r *Retrieve[K, E]) execKeys(ctx context.Context, snap Snapshot) ([]K, error) {
	var (
		keys       = r.filter.keys.Keys()
		notFound   []K
		validCount int
		gorpCtx    = newContext(ctx, snap)
		capacity   = len(keys)
		stops      = r.limit > 0 && !r.keysRequired()
	)
	if r.limit > 0 {
		capacity = min(capacity, r.limit)
	}
	// An index need not return its keys in storage order, so a page sorts them into it.
	if r.after != nil {
		keys = storageOrder(keys, r.after)
	} else if r.limit > 0 && !r.IsBareKeys() && !r.filter.keys.Ranked() {
		keys = storageOrder(keys, nil)
	}
	r.entries.ensureCap(capacity)
	// Nothing can reject the one candidate of a read of one key with no eval filter, so
	// it decodes straight into the bound entry.
	s := sink[K, E]{reader: wrapReader[K, E](snap, r.keyPrefix)}
	s.bind(&r.entries, len(keys) == 1 && r.filter.eval == nil)
	s.owned = r.owned
	for i, k := range keys {
		if stops && validCount == r.limit {
			break
		}
		s.left = len(keys) - i
		if r.limit > 0 {
			s.left = max(min(s.left, r.limit-validCount), 1)
		}
		found, match, err := r.filter.read(gorpCtx, k, r.prefix, &s)
		if err != nil {
			s.flush()
			return nil, err
		}
		if !found {
			notFound = append(notFound, k)
			continue
		}
		if match {
			validCount++
			if r.limit == 0 || validCount <= r.limit {
				s.keep()
			}
		}
	}
	s.flush()
	r.entries.changes += s.kept
	return notFound, nil
}

// encodedAfter returns the encoded form of the keyspace cursor, or nil when the query
// has none.
func (r Retrieve[K, E]) encodedAfter() []byte {
	if r.after == nil {
		return nil
	}
	codec := key.NewCodec[K](nil)
	return bytes.Clone(codec.Encode(*r.after))
}

// storageOrder returns a copy of keys in the order a table scan visits them. A non-nil
// after drops the keys that a scan visits at or before it.
func storageOrder[K Key](keys []K, after *K) []K {
	type encoded struct {
		key K
		raw []byte
	}
	var (
		codec = key.NewCodec[K](nil)
		pairs = make([]encoded, len(keys))
	)
	for i, k := range keys {
		pairs[i] = encoded{key: k, raw: bytes.Clone(codec.Encode(k))}
	}
	slices.SortFunc(pairs, func(a, b encoded) int {
		return bytes.Compare(a.raw, b.raw)
	})
	sorted := make([]K, 0, len(pairs))
	var bound []byte
	if after != nil {
		bound = bytes.Clone(codec.Encode(*after))
	}
	for _, p := range pairs {
		if bound == nil || bytes.Compare(p.raw, bound) > 0 {
			sorted = append(sorted, p.key)
		}
	}
	return sorted
}

func (r *Retrieve[K, E]) execFilter(ctx context.Context, snap Snapshot) (err error) {
	var (
		validCount int
		match      bool
		gorpCtx    = newContext(ctx, snap)
		s          sink[K, E]
	)
	s.bind(&r.entries, false)
	s.owned = r.owned
	reader := wrapReader[K, E](snap, r.keyPrefix)
	iter, err := reader.OpenIterator(
		IterOptions{prefix: r.prefix, after: r.encodedAfter()},
	)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Combine(err, iter.Close())
	}()
	for iter.First(); iter.Valid(); iter.Next() {
		rawKey := iter.Key()
		rawValue := iter.Iterator.Value()
		rawMatched, rErr := r.filter.matchRaw(rawKey, rawValue)
		if rErr != nil {
			s.flush()
			return rErr
		}
		if !rawMatched {
			continue
		}
		if r.limit > 0 {
			s.left = r.limit - validCount
		}
		v, dErr := s.decode(reader.snap, rawValue)
		if dErr != nil {
			s.flush()
			return dErr
		}
		match, err = r.match(gorpCtx, v, rawKey, rawValue)
		if err != nil {
			s.flush()
			return err
		}
		if match {
			validCount += 1
			s.keep()
			if validCount == r.limit {
				break
			}
		}
	}
	s.flush()
	r.entries.changes += s.kept
	if r.entries.IsMultiple() || !r.entries.Bound() {
		return err
	}
	if r.entries.changes == 0 {
		return errNoMatch[E]()
	}
	return err
}

// minWalkBatch is the fewest keys an ordered walk takes from its index at a time, so a
// filter that rejects most entries does not cost one index lock per entry.
const minWalkBatch = 128

// execOrdered walks the configured OrderQuery, fetching entries per-key in walk order
// and matching each against the filter until it collects the limit.
func (r *Retrieve[K, E]) execOrdered(ctx context.Context, snap Snapshot) error {
	var (
		matched []E
		batch   int
		s       = sink[K, E]{reader: wrapReader[K, E](snap, r.keyPrefix)}
	)
	if r.limit > 0 {
		batch = max(r.limit, minWalkBatch)
	}
	// A walk with no limit keeps every match and sorts them into place at the end.
	snapshot := batch == 0
	// A walk with a limit keeps its matches in walk order, so it decodes them straight
	// into the values that BindValues bound.
	direct := !snapshot && r.entries.values != nil && r.entries.values.multiple()
	if direct {
		r.entries.ensureCap(min(r.limit, minWalkBatch))
		s.bind(&r.entries, false)
	} else {
		matched = make([]E, 0, min(r.limit, minWalkBatch))
		s.bind(&Entries[K, E]{entries: &matched}, false)
	}
	moved := make(map[K]E)
	if err := r.walkOrdered(
		newContext(ctx, snap),
		&s,
		batch,
		snapshot,
		moved,
	); err != nil {
		return err
	}
	s.flush()
	switch {
	case direct && len(moved) == 0:
		r.entries.changes += s.kept
		return nil
	case direct:
		matched = r.entries.values.all()
	}
	if snapshot || len(moved) > 0 {
		matched = r.orderBy.sort(append(matched, slices.Collect(maps.Values(moved))...))
	}
	if r.limit > 0 {
		matched = matched[:min(r.limit, len(matched))]
	}
	r.entries.replace(matched)
	if r.entries.IsMultiple() || !r.entries.Bound() || len(matched) > 0 {
		return nil
	}
	return errNoMatch[E]()
}

// walkOrdered walks the OrderQuery in batches of batch keys and keeps each match in s
// until s holds the limit. A walk with snapshot set keeps every match. It adds the
// matches that a commit moved out of walk order to moved, by key.
func (r *Retrieve[K, E]) walkOrdered(
	ctx Context,
	s *sink[K, E],
	batch int,
	snapshot bool,
	moved map[K]E,
) error {
	counted := set.New[K]()
	for k, holds := range r.orderBy.walk(r.filter.keys, batch) {
		// A commit between two batches can move a counted key ahead of the walk.
		if counted.Contains(k) {
			continue
		}
		if r.limit > 0 {
			s.left = r.limit - s.kept
		}
		_, match, err := r.filter.read(ctx, k, r.prefix, s)
		if err != nil {
			return err
		}
		if !match {
			continue
		}
		if snapshot {
			s.keep()
			continue
		}
		// A commit between the walk and the read can move the entry, so it is sorted
		// into place at the end by the value it holds now.
		if !holds(s.cur) {
			moved[k] = s.detach()
			continue
		}
		counted.Add(k)
		delete(moved, k)
		s.keep()
		if r.limit > 0 && s.kept == r.limit {
			break
		}
	}
	return nil
}

// errNoMatch returns the error of a read of one entry that matches nothing.
func errNoMatch[E any]() error {
	return errors.Wrapf(
		query.ErrNotFound,
		"no %s found matching query",
		types.PluralName[E](),
	)
}
