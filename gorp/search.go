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

	"github.com/synnaxlabs/gorp/internal/index"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/search"
)

// SearchIndex is an in-memory full-text index on text extracted from entries of type
// E. It matches each word of a search term against the words of that text exactly, by
// prefix, or within one edit. Construct via NewSearchIndex or NewWeightedSearchIndex
// and register on a Table through TableConfig.Indexes.
type SearchIndex[K Key, E Entry[K]] struct {
	// name is the human-readable index name, used in diagnostics.
	name string
	// text reads the indexed text from an entry, and secondary the text that ranks
	// below it, or is nil.
	text, secondary func(e *E) []string
	store           *index.Search[*txState, K]
}

// NewSearchIndex constructs a SearchIndex over the text that text returns for each
// entry. The returned index is empty; register it on a Table through
// TableConfig.Indexes to populate it from the existing table contents and keep it in
// sync with future writes. text reads the stored entry and must not change it.
func NewSearchIndex[K Key, E Entry[K]](
	name string,
	text func(e *E) []string,
) *SearchIndex[K, E] {
	return &SearchIndex[K, E]{
		name:  name,
		text:  text,
		store: index.NewSearch[*txState, K](),
	}
}

// NewWeightedSearchIndex constructs a SearchIndex as NewSearchIndex does, over the text
// that text returns and the secondary text that secondary returns for each entry. A
// match in secondary text ranks below the same match in text, and ties between matches
// break on the words of text alone.
func NewWeightedSearchIndex[K Key, E Entry[K]](
	name string,
	text, secondary func(e *E) []string,
) *SearchIndex[K, E] {
	s := NewSearchIndex[K, E](name, text)
	s.secondary = secondary
	return s
}

// textOf returns the indexed text of entry.
func (s *SearchIndex[K, E]) textOf(entry *E) search.Text {
	t := search.Text{Primary: s.text(entry)}
	if s.secondary != nil {
		t.Secondary = s.secondary(entry)
	}
	return t
}

// Name implements Index.
func (s *SearchIndex[K, E]) Name() string { return s.name }

func (s *SearchIndex[K, E]) populate() (func(*E), func(error)) {
	insert, finish := s.store.Populate()
	return func(entry *E) { insert((*entry).GorpKey(), s.textOf(entry)) },
		func(err error) { finish(populateErr(s.name, err)) }
}

func (s *SearchIndex[K, E]) stageSet(tx Tx, entry *E) {
	s.store.Stage(tx.txIdentity(), (*entry).GorpKey(), s.textOf(entry))
}

func (s *SearchIndex[K, E]) stageDelete(tx Tx, key K) {
	s.store.StageDelete(tx.txIdentity(), key)
}

// Search returns the keys of the entries that match q.Term, closest match first, as
// search.Index.Search does. Search merges committed index state with the changes staged
// against snap; pass the DB to read committed state only. Search panics if snap is nil.
//
// Search blocks until the index has finished populating. If population failed, Search
// scans every entry through snap instead, so it returns the same result at scan cost.
func (s *SearchIndex[K, E]) Search(
	ctx context.Context,
	snap Snapshot,
	q search.Query[K],
) (search.Result[K], error) {
	checkForNilTx("SearchIndex.Search", snap)
	if err := checkOpen(snap); err != nil {
		return search.Result[K]{}, err
	}
	if err := s.store.Wait(ctx); errors.Is(err, ErrIndexInvalid) {
		idx, err := s.scan(ctx, snap)
		if err != nil {
			return search.Result[K]{}, err
		}
		return idx.Search(q), nil
	} else if err != nil {
		return search.Result[K]{}, err
	}
	return s.store.Get(scopeOf(snap), q)
}

// tiers returns the tiers of the entries that match term, as Search reads them before
// its full-match check.
func (s *SearchIndex[K, E]) tiers(
	ctx context.Context,
	snap Snapshot,
	term string,
) (search.Tiers[K], error) {
	checkForNilTx("SearchIndex.Filter", snap)
	if err := checkOpen(snap); err != nil {
		return search.Tiers[K]{}, err
	}
	if err := s.store.Wait(ctx); errors.Is(err, ErrIndexInvalid) {
		idx, err := s.scan(ctx, snap)
		if err != nil {
			return search.Tiers[K]{}, err
		}
		return idx.Match(term, nil), nil
	} else if err != nil {
		return search.Tiers[K]{}, err
	}
	return s.store.Tiers(scopeOf(snap), term)
}

// Filter returns a Filter matching the entries that Search returns for term. Under And,
// the entries match every word of term when the other filters of the And keep an entry
// that matches every word in text, not secondary text, and match any word otherwise. A
// Retrieve returns the entries closest match first, also when other filters narrow
// them, so Limit keeps the closest matches.
func (s *SearchIndex[K, E]) Filter(term string) Filter[K, E] {
	tiers := func(ctx context.Context, snap Snapshot) (search.Tiers[K], error) {
		return s.tiers(ctx, snap, term)
	}
	return Filter[K, E]{
		resolve: func(ctx context.Context, snap Snapshot) (resolved[K, E], error) {
			return gate[K, E](ctx, snap, tiers, nil)
		},
		tiers: tiers,
	}
}

// scan returns an index of every entry that snap reads.
func (s *SearchIndex[K, E]) scan(
	ctx context.Context,
	snap Snapshot,
) (*search.Index[K], error) {
	entries, closer, err := wrapReader[K, E](snap, nil).OpenNexter(ctx)
	if err != nil {
		return nil, err
	}
	idx := search.New[K]()
	for e := range entries {
		idx.SetText(e.GorpKey(), s.textOf(&e))
	}
	if err = closer.Close(); err != nil {
		return nil, err
	}
	return idx, nil
}
