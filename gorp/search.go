// Copyright 2027 Synnax Labs, Inc.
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
	text, secondary func(e E) []string
	store           *index.Search[*txState, K]
	// more finds matches in text that the index does not hold, or is nil.
	more MoreMatchesFunc[K]
}

// MoreMatchesFunc returns the entries that match term in text that a SearchIndex does
// not hold, as snap sees them.
type MoreMatchesFunc[K Key] func(
	ctx context.Context,
	snap Snapshot,
	term string,
) (search.Result[K], error)

// Extend returns a view of s that also finds the entries that more matches in full, as
// search.Result.Join adds them. The view holds no entries of its own. It is for Search
// and Filter, not for TableConfig.Indexes.
func (s *SearchIndex[K, E]) Extend(more MoreMatchesFunc[K]) *SearchIndex[K, E] {
	view := *s
	view.more = more
	return &view
}

// NewSearchIndex constructs a SearchIndex over the text that text returns for each
// entry. The returned index is empty; register it on a Table through
// TableConfig.Indexes to populate it from the existing table contents and keep it in
// sync with future writes. text reads the stored entry and must not change it.
func NewSearchIndex[K Key, E Entry[K]](
	name string,
	text func(e E) []string,
) *SearchIndex[K, E] {
	return &SearchIndex[K, E]{
		name:  name,
		text:  text,
		store: index.NewSearch[*txState, K](index.DefaultRetained),
	}
}

// NewWeightedSearchIndex constructs a SearchIndex as NewSearchIndex does, over the text
// that text returns and the secondary text that secondary returns for each entry. A
// match in secondary text ranks below the same match in text, and ties between matches
// break on the words of text alone.
func NewWeightedSearchIndex[K Key, E Entry[K]](
	name string,
	text, secondary func(e E) []string,
) *SearchIndex[K, E] {
	s := NewSearchIndex[K, E](name, text)
	s.secondary = secondary
	return s
}

func (s *SearchIndex[K, E]) textOf(entry E) search.Text {
	t := search.Text{Primary: s.text(entry)}
	if s.secondary != nil {
		t.Secondary = s.secondary(entry)
	}
	return t
}

// Name implements Index.
func (s *SearchIndex[K, E]) Name() string { return s.name }

func (s *SearchIndex[K, E]) populate() (func(E), func(error)) {
	insert, finish := s.store.Populate()
	return func(entry E) { insert(entry.GorpKey(), s.textOf(entry)) },
		func(err error) { finish(populateErr(s.name, err)) }
}

func (s *SearchIndex[K, E]) stageSet(tx Tx, entry E) {
	s.store.Stage(tx.txIdentity(), entry.GorpKey(), s.textOf(entry))
}

func (s *SearchIndex[K, E]) stageDelete(tx Tx, key K) {
	s.store.StageDelete(tx.txIdentity(), key)
}

// Search returns the keys of the entries that match q.Term, closest match first, as
// search.Index.Search does. Search merges committed index state with the changes staged
// against snap; pass the DB to read committed state only. Search panics if snap is nil.
//
// Search blocks until the index has finished populating. It fails if population
// failed.
func (s *SearchIndex[K, E]) Search(
	ctx context.Context,
	snap Snapshot,
	q search.Query[K],
) (search.Result[K], error) {
	checkForNilTx("SearchIndex.Search", snap)
	if err := checkOpen(snap); err != nil {
		return search.Result[K]{}, err
	}
	if err := s.store.Wait(ctx); err != nil {
		return search.Result[K]{}, err
	}
	res, err := s.store.Get(scopeOf(snap), q)
	if err != nil || s.more == nil {
		return res, err
	}
	more, err := s.more(ctx, snap, q.Term)
	if err != nil {
		return search.Result[K]{}, err
	}
	return res.Join(q, more), nil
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
	if err := s.store.Wait(ctx); err != nil {
		return search.Tiers[K]{}, err
	}
	tiers, err := s.store.Tiers(scopeOf(snap), term)
	if err != nil || s.more == nil {
		return tiers, err
	}
	more, err := s.more(ctx, snap, term)
	if err != nil {
		return search.Tiers[K]{}, err
	}
	return tiers.Join(more), nil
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
		resolve: func(ctx context.Context, snap Snapshot, _ *K) (resolved[K, E], error) {
			return gate[K, E](ctx, snap, tiers, nil)
		},
		tiers: tiers,
	}
}
