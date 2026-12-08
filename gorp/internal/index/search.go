// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index

import (
	"context"
	"sync"

	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/set"
)

// Search is a full-text index of the text that each primary key of type K holds. Search
// is safe for concurrent use.
type Search[S Scope, K comparable] struct {
	// mu guards population.err, and orders writes after the bulk load. Populate holds
	// it for writing until the load finishes.
	mu         sync.RWMutex
	population population
	committed  *search.Index[K]
	overlay    overlay[S, *texts[K]]
}

// texts is the text that one scope has staged for each key. A nil primary text marks a
// deleted key.
type texts[K comparable] struct {
	// keys holds each staged key once, in the order it was first staged, so equal
	// matches rank in the same order on every search.
	keys []K
	text map[K][]string
	// secondary holds the secondary text of each key that has any. It stays nil for an
	// index with no secondary text.
	secondary map[K][]string
	retained  int
}

func (t *texts[K]) set(key K, text search.Text) {
	if _, ok := t.text[key]; !ok {
		t.keys = append(t.keys, key)
	}
	t.text[key] = text.Primary
	if text.Secondary != nil {
		if t.secondary == nil {
			t.secondary = make(map[K][]string)
		}
		t.secondary[key] = text.Secondary
	} else if t.secondary != nil {
		delete(t.secondary, key)
	}
}

func (t *texts[K]) get(key K) search.Text {
	return search.Text{Primary: t.text[key], Secondary: t.secondary[key]}
}

func (t *texts[K]) isEmpty() bool { return len(t.keys) == 0 }

func newTexts[K comparable](retained int) func() *texts[K] {
	return func() *texts[K] {
		return &texts[K]{text: make(map[K][]string), retained: retained}
	}
}

// reset empties t for the next scope. It drops the storage of t when it grew past
// retained, so that one large transaction does not hold it.
func (t *texts[K]) reset() {
	if len(t.keys) > t.retained {
		t.keys, t.text, t.secondary = nil, make(map[K][]string), nil
		return
	}
	clear(t.keys)
	t.keys = t.keys[:0]
	clear(t.text)
	clear(t.secondary)
}

// NewSearch returns an empty Search that waits for its bulk load. retained is as
// in NewMulti.
func NewSearch[S Scope, K comparable](retained int) *Search[S, K] {
	s := &Search[S, K]{population: newPopulation(), committed: search.New[K]()}
	s.overlay.create, s.overlay.flush = newTexts[K](retained), s.flush
	return s
}

// Populate starts the bulk load and locks the index until it finishes. insert adds the
// committed text of a key. finish ends the load and must be called exactly once; a
// non-nil err makes the index invalid, and every later read returns err.
func (s *Search[S, K]) Populate() (insert func(K, search.Text), finish func(err error)) {
	s.mu.Lock()
	return func(key K, text search.Text) { s.committed.SetText(key, text) },
		func(err error) {
			s.population.finish(err)
			s.mu.Unlock()
		}
}

// Wait blocks until the bulk load finishes or ctx is done. It returns the load's error
// or ctx.Err().
func (s *Search[S, K]) Wait(ctx context.Context) error {
	return s.population.wait(ctx)
}

// setCommitted replaces the committed text of key.
func (s *Search[S, K]) setCommitted(key K, text search.Text) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.committed.SetText(key, text)
}

// deleteCommitted removes key from committed state.
func (s *Search[S, K]) deleteCommitted(key K) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.committed.Delete(key)
}

// Stage replaces the text of key in the changes of scope. The change applies to
// committed state when scope commits.
func (s *Search[S, K]) Stage(scope S, key K, text search.Text) {
	if isNone(scope) {
		s.setCommitted(key, text)
		return
	}
	if text.Primary == nil {
		text.Primary = []string{}
	}
	s.overlay.load(scope).set(key, text)
}

// StageDelete removes key in the changes of scope. The removal applies to committed
// state when scope commits.
func (s *Search[S, K]) StageDelete(scope S, key K) {
	if isNone(scope) {
		s.deleteCommitted(key)
		return
	}
	s.overlay.load(scope).set(key, search.Text{})
}

// Get returns the keys that match q, closest match first, with the changes of scope
// applied. It blocks until the bulk load finishes.
func (s *Search[S, K]) Get(scope S, q search.Query[K]) (search.Result[K], error) {
	<-s.population.done
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.population.err; err != nil {
		return search.Result[K]{}, err
	}
	staged, ok := s.overlay.get(scope)
	if !ok {
		return s.committed.Search(q), nil
	}
	pending, except := stagedIndex(staged, q.Except)
	committed := s.committed.Search(
		search.Query[K]{Term: q.Term, Except: except, Limit: q.Limit},
	)
	return search.Merge(q.Limit, committed, pending.Search(q)), nil
}

// Tiers returns the tiers of the entries that match term, with the changes of scope
// applied, as Get reads them before its full-match check. It blocks until the bulk load
// finishes.
func (s *Search[S, K]) Tiers(scope S, term string) (search.Tiers[K], error) {
	<-s.population.done
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.population.err; err != nil {
		return search.Tiers[K]{}, err
	}
	staged, ok := s.overlay.get(scope)
	if !ok {
		return s.committed.Match(term, nil), nil
	}
	pending, except := stagedIndex(staged, nil)
	return search.MergeTiers(
		s.committed.Match(term, except),
		pending.Match(term, nil),
	), nil
}

// stagedIndex returns an index of the staged text, and the keys to leave out of the
// committed index: the staged keys, and the keys that except refuses. Both hold the
// changes staged when stagedIndex returns, so a later change leaves no key out of both.
func stagedIndex[K comparable](
	staged *texts[K],
	except func(K) bool,
) (*search.Index[K], func(K) bool) {
	pending, keys := search.New[K](), set.New(staged.keys...)
	for _, key := range staged.keys {
		if text := staged.get(key); text.Primary != nil {
			pending.SetText(key, text)
		}
	}
	return pending, func(key K) bool {
		return keys.Contains(key) || (except != nil && except(key))
	}
}

func (s *Search[S, K]) flush(staged *texts[K]) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, key := range staged.keys {
		text := staged.get(key)
		if text.Primary == nil {
			s.committed.Delete(key)
			continue
		}
		s.committed.SetText(key, text)
	}
}
