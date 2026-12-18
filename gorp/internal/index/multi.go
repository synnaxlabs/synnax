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
	"maps"
	"slices"
	"sync"

	"github.com/synnaxlabs/x/set"
)

// Multi is an exact-match index from values of type V to the primary keys of type K
// that hold them. Unlike Lookup, one key can hold any number of values. Multi is safe
// for concurrent use.
type Multi[S Scope, K, V comparable] struct {
	// mu guards forward, reverse, none, fresh, and population.err. Populate holds it
	// for writing until the load finishes.
	mu         sync.RWMutex
	population population
	forward    map[V]holders[K]
	reverse    map[K][]V
	// none holds the keys that hold no value.
	none set.Set[K]
	// fresh holds the keys that a transaction staged with no value and that held
	// nothing before, so that such a key needs no delta. Transactions write one at a
	// time, so one list serves them all.
	fresh struct {
		scope S
		keys  set.Set[K]
		// peak is the most keys that keys held since the last finish. A cleared map
		// keeps the room of its peak, so finishFresh drops keys by it.
		peak       int
		registered bool
	}
	// endFresh is finishFresh, bound once so that registering it allocates nothing.
	endFresh func(committed bool)
	overlay  overlay[S, *delta[K, V]]
	retained int
}

// NewMulti returns an empty Multi that waits for its bulk load. The storage of staged
// changes keeps room for retained entries between scopes, and a scope that stages more
// drops it when it ends.
func NewMulti[S Scope, K, V comparable](retained int) *Multi[S, K, V] {
	m := &Multi[S, K, V]{
		population: newPopulation(),
		forward:    make(map[V]holders[K]),
		reverse:    make(map[K][]V),
		none:       make(set.Set[K]),
		retained:   retained,
	}
	m.overlay.create, m.overlay.flush = newDelta[K, V](retained), m.flush
	m.endFresh = m.finishFresh
	return m
}

// Populate starts the bulk load and locks the index until it finishes. insert adds a
// committed mapping. finish ends the load and must be called exactly once; a non-nil
// err makes the index invalid, and every later read returns err.
func (m *Multi[S, K, V]) Populate() (insert func(K, []V), finish func(err error)) {
	m.mu.Lock()
	return m.put, func(err error) {
		m.population.finish(err)
		m.mu.Unlock()
	}
}

// Wait blocks until the bulk load finishes or ctx is done. It returns the load's error
// or ctx.Err().
func (m *Multi[S, K, V]) Wait(ctx context.Context) error {
	return m.population.wait(ctx)
}

// setCommitted maps key to values in committed state, replacing its prior values.
func (m *Multi[S, K, V]) setCommitted(key K, values []V) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.put(key, values)
}

func (m *Multi[S, K, V]) deleteCommitted(key K) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.remove(key)
}

// Stage maps key to values in the changes of scope. The change applies to committed
// state when scope commits.
func (m *Multi[S, K, V]) Stage(scope S, key K, values []V) {
	if isNone(scope) {
		m.setCommitted(key, values)
		return
	}
	if len(values) == 0 && m.stageFresh(scope, key) {
		return
	}
	m.unstageFresh(scope, key)
	m.overlay.load(scope).set(key, slices.Clone(values))
}

// stageFresh adds key to fresh when key holds nothing in committed state or in the
// changes of scope. It returns false when key holds something, or before the bulk load
// finishes.
func (m *Multi[S, K, V]) stageFresh(scope S, key K) bool {
	select {
	case <-m.population.done:
	default:
		return false
	}
	if d, ok := m.overlay.get(scope); ok {
		if _, staged := d.state[key]; staged {
			return false
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.population.err != nil || m.none.Contains(key) {
		return false
	}
	if _, held := m.reverse[key]; held {
		return false
	}
	if !m.fresh.registered {
		m.fresh.scope, m.fresh.registered = scope, true
		scope.OnCleanup(m.endFresh)
	}
	if m.fresh.keys == nil {
		m.fresh.keys = make(set.Set[K])
	}
	m.fresh.keys.Add(key)
	m.fresh.peak = max(m.fresh.peak, len(m.fresh.keys))
	return true
}

// unstageFresh removes key from fresh for scope and reports whether fresh held it. Only
// the goroutine of the writing transaction changes fresh, so it reads fresh unlocked.
func (m *Multi[S, K, V]) unstageFresh(scope S, key K) bool {
	if !m.fresh.registered || m.fresh.scope != scope || !m.fresh.keys.Contains(key) {
		return false
	}
	m.mu.Lock()
	m.fresh.keys.Remove(key)
	m.mu.Unlock()
	return true
}

// finishFresh moves fresh into none when its transaction committed, and drops fresh
// otherwise.
func (m *Multi[S, K, V]) finishFresh(committed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if committed {
		maps.Copy(m.none, m.fresh.keys)
	}
	if m.fresh.peak > m.retained {
		m.fresh.keys = nil
	} else {
		clear(m.fresh.keys)
	}
	var none S
	m.fresh.scope, m.fresh.peak, m.fresh.registered = none, 0, false
}

// freshOf reports whether key is in fresh for scope. Call it with mu held.
func (m *Multi[S, K, V]) freshOf(scope S, key K) bool {
	return m.fresh.registered && m.fresh.scope == scope && m.fresh.keys.Contains(key)
}

// Current reports whether key holds exactly values, with the changes of scope applied,
// so that staging values for key would change nothing. It is false until the bulk load
// finishes, and false after the load fails.
func (m *Multi[S, K, V]) Current(scope S, key K, values []V) bool {
	select {
	case <-m.population.done:
	default:
		return false
	}
	if d, ok := m.overlay.get(scope); ok {
		if s, ok := d.state[key]; ok {
			return !s.deleted && slices.Equal(s.values, values)
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.population.err != nil {
		return false
	}
	if prev, ok := m.reverse[key]; ok {
		return slices.Equal(prev, values)
	}
	return len(values) == 0 && (m.none.Contains(key) || m.freshOf(scope, key))
}

// StageDelete removes key in the changes of scope. The removal applies to committed
// state when scope commits.
func (m *Multi[S, K, V]) StageDelete(scope S, key K) {
	if isNone(scope) {
		m.deleteCommitted(key)
		return
	}
	// A key in fresh holds nothing in committed state, so its delete changes nothing.
	if m.unstageFresh(scope, key) {
		return
	}
	m.overlay.load(scope).delete(key)
}

// Get returns the keys that hold any of values, with the changes of scope applied, in
// the order of values. A key that holds more than one of values comes once, at the
// first of them. It blocks until the bulk load finishes. The caller owns the returned
// slice, which is never nil.
func (m *Multi[S, K, V]) Get(scope S, values ...V) ([]K, error) {
	if len(values) == 0 {
		return []K{}, nil
	}
	<-m.population.done
	m.mu.RLock()
	defer m.mu.RUnlock()
	if err := m.population.err; err != nil {
		return nil, err
	}
	return orderedKeys(&m.overlay, scope, values, func(keys []K, v V) []K {
		return m.forward[v].appendTo(keys)
	}), nil
}

// GetEach returns, at each position of values, the keys that hold that value, as Get
// does for one value, under one wait and one lock. A position whose value no key holds
// is nil, and GetEach returns nil when no key holds any of values.
func (m *Multi[S, K, V]) GetEach(scope S, values []V) ([][]K, error) {
	<-m.population.done
	m.mu.RLock()
	defer m.mu.RUnlock()
	if err := m.population.err; err != nil {
		return nil, err
	}
	var out [][]K
	d, staged := m.overlay.get(scope)
	for i, v := range values {
		h, held := m.forward[v]
		if !staged && !held {
			continue
		}
		if out == nil {
			out = make([][]K, len(values))
		}
		if !staged {
			out[i] = h.appendTo(nil)
			continue
		}
		committed := set.New[K]()
		h.addTo(committed)
		out[i] = d.merge(committed, values[i:i+1])
	}
	return out, nil
}

// Empty reports whether no key holds a value in committed state, in the changes of
// scope, or in the changes of a scope in its commit. It is false until the bulk load
// finishes, and after the load fails.
func (m *Multi[S, K, V]) Empty(scope S) bool {
	select {
	case <-m.population.done:
	default:
		return false
	}
	// The changes go first: a commit flushes them into committed state before it drops
	// them, so a holder in either is seen.
	if m.staged(scope) {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.population.err == nil && len(m.forward) == 0
}

// staged reports whether scope, or a scope in its commit, staged a value.
func (m *Multi[S, K, V]) staged(scope S) bool {
	o := &m.overlay
	o.mu.RLock()
	defer o.mu.RUnlock()
	if isNone(o.scope) || (o.scope != scope && !o.scope.Committing()) {
		return false
	}
	return len(o.d.forward) > 0
}

// CommittingEach returns, at each position of values, the keys that a transaction in
// its commit maps to that value. See Lookup.Committing for its contract.
func (m *Multi[S, K, V]) CommittingEach(values []V) [][]K {
	return committingEach(&m.overlay, values)
}

// Committing returns the keys that a transaction in its commit maps to any of values.
// See Lookup.Committing for its contract.
func (m *Multi[S, K, V]) Committing(values ...V) []K {
	return committingKeys(&m.overlay, values)
}

// Holding returns the keys that hold at least one value when holding is true, and the
// keys that hold none when holding is false, with the changes of scope applied. It
// blocks until the bulk load finishes. The caller owns the returned slice, which is
// never nil.
func (m *Multi[S, K, V]) Holding(scope S, holding bool) ([]K, error) {
	<-m.population.done
	m.mu.RLock()
	defer m.mu.RUnlock()
	if err := m.population.err; err != nil {
		return nil, err
	}
	keys := make(set.Set[K])
	if holding {
		for k := range m.reverse {
			keys.Add(k)
		}
	} else {
		maps.Copy(keys, m.none)
		if m.fresh.registered && m.fresh.scope == scope {
			maps.Copy(keys, m.fresh.keys)
		}
	}
	if d, ok := m.overlay.get(scope); ok {
		d.applyHolding(keys, holding)
	}
	return keys.Slice(), nil
}

// CommittingHolding returns the keys that a transaction in its commit leaves holding
// at least one value when holding is true, or holding none when holding is false. See
// Lookup.Committing for its contract.
func (m *Multi[S, K, V]) CommittingHolding(holding bool) []K {
	keys := make(set.Set[K])
	m.overlay.mu.RLock()
	if d, ok := m.overlay.committing(); ok {
		d.applyHolding(keys, holding)
	}
	m.overlay.mu.RUnlock()
	if !holding {
		m.mu.RLock()
		if m.fresh.registered && m.fresh.scope.Committing() {
			maps.Copy(keys, m.fresh.keys)
		}
		m.mu.RUnlock()
	}
	return keys.Slice()
}

// CommittingValue reports whether a commit in flight adds a holder of v.
func (m *Multi[S, K, V]) CommittingValue(v V) bool {
	m.overlay.mu.RLock()
	defer m.overlay.mu.RUnlock()
	d, ok := m.overlay.committing()
	return ok && d.forward[v].len() > 0
}

// HeldValues returns those of values that at least one key that in accepts holds, with
// the changes of scope applied. It blocks until the bulk load finishes, and calls in
// with the index locked.
func (m *Multi[S, K, V]) HeldValues(
	scope S,
	values []V,
	in func(K) bool,
) (set.Set[V], error) {
	<-m.population.done
	m.mu.RLock()
	defer m.mu.RUnlock()
	if err := m.population.err; err != nil {
		return nil, err
	}
	d, staged := m.overlay.get(scope)
	// kept reports whether a committed holder keeps its values under the changes.
	kept := func(k K) bool {
		if staged {
			if _, changed := d.state[k]; changed {
				return false
			}
		}
		return in(k)
	}
	held := make(set.Set[V])
	for _, v := range values {
		if m.forward[v].some(kept) || (staged && d.forward[v].some(in)) {
			held.Add(v)
		}
	}
	return held, nil
}

// Values returns every value that at least one key holds, with the changes of scope
// applied. It blocks until the bulk load finishes. The caller owns the returned set.
func (m *Multi[S, K, V]) Values(scope S) (set.Set[V], error) {
	<-m.population.done
	m.mu.RLock()
	defer m.mu.RUnlock()
	if err := m.population.err; err != nil {
		return nil, err
	}
	d, staged := m.overlay.get(scope)
	// kept reports whether a committed holder keeps its values under the changes.
	kept := func(k K) bool {
		if staged {
			if _, changed := d.state[k]; changed {
				return false
			}
		}
		return true
	}
	values := make(set.Set[V], len(m.forward))
	for v, h := range m.forward {
		if h.some(kept) {
			values.Add(v)
		}
	}
	if staged {
		for v, h := range d.forward {
			if h.len() > 0 {
				values.Add(v)
			}
		}
	}
	return values, nil
}

// CommittingValues returns the values that a transaction in its commit maps to at least
// one key. See Lookup.Committing for its contract.
func (m *Multi[S, K, V]) CommittingValues() []V {
	m.overlay.mu.RLock()
	defer m.overlay.mu.RUnlock()
	d, ok := m.overlay.committing()
	if !ok {
		return nil
	}
	var values []V
	for v, h := range d.forward {
		if h.len() > 0 {
			values = append(values, v)
		}
	}
	return values
}

// Held returns the values that key holds, with the changes of scope applied. It
// returns false when the bulk load has not finished or failed.
func (m *Multi[S, K, V]) Held(scope S, key K) ([]V, bool) {
	select {
	case <-m.population.done:
	default:
		return nil, false
	}
	if d, ok := m.overlay.get(scope); ok {
		if s, ok := d.state[key]; ok {
			return s.values, true
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.population.err != nil {
		return nil, false
	}
	return m.reverse[key], true
}

func (m *Multi[S, K, V]) put(key K, values []V) {
	if prev, ok := m.reverse[key]; ok && slices.Equal(prev, values) {
		return
	}
	if len(values) == 0 && m.none.Contains(key) {
		return
	}
	m.remove(key)
	if len(values) == 0 {
		m.none.Add(key)
		return
	}
	values = slices.Clone(values)
	m.reverse[key] = values
	for _, v := range values {
		addHolder(m.forward, v, key)
	}
}

func (m *Multi[S, K, V]) remove(key K) {
	m.none.Remove(key)
	prev, ok := m.reverse[key]
	if !ok {
		return
	}
	for _, v := range prev {
		removeHolder(m.forward, v, key)
	}
	delete(m.reverse, key)
}

func (m *Multi[S, K, V]) flush(d *delta[K, V]) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, s := range d.state {
		if s.deleted {
			m.remove(k)
			continue
		}
		m.put(k, s.values)
	}
}
