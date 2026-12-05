// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package stamp records which keys changed after a point that a reader saw.
package stamp

import (
	"slices"
	"sync"
)

// Set gives each key a new stamp when it changes, so a reader can ask which keys
// changed after a stamp that it saw. It is safe for concurrent use. It holds one entry
// per key that ever moved.
type Set[K comparable] struct {
	mu   sync.Mutex
	last uint64
	of   map[K]uint64
	// log holds each key at each stamp it took, in stamp order. An entry is stale
	// once its key takes a newer stamp; Since skips it, and Move drops the stale
	// entries when they outnumber the keys.
	log []entry[K]
}

type entry[K comparable] struct {
	stamp uint64
	key   K
}

// New returns an empty Set. Its stamps start above zero, so a since of zero names a
// point before every change.
func New[K comparable]() *Set[K] { return &Set[K]{last: 1, of: make(map[K]uint64)} }

// Move gives each key in keys one new stamp.
func (s *Set[K]) Move(keys ...K) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last++
	for _, k := range keys {
		if s.of[k] == s.last {
			continue
		}
		s.of[k] = s.last
		s.log = append(s.log, entry[K]{stamp: s.last, key: k})
	}
	if len(s.log) > 2*len(s.of) {
		live := s.log[:0]
		for _, e := range s.log {
			if s.of[e.key] == e.stamp {
				live = append(live, e)
			}
		}
		clear(s.log[len(live):])
		s.log = live
	}
}

// Since returns the keys whose stamp is newer than since, in no order, and the newest
// stamp. It costs the number of moves after since, not the number of keys.
func (s *Set[K]) Since(since uint64) ([]K, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, _ := slices.BinarySearchFunc(s.log, since+1, func(e entry[K], t uint64) int {
		if e.stamp < t {
			return -1
		}
		if e.stamp > t {
			return 1
		}
		return 0
	})
	var keys []K
	for _, e := range s.log[i:] {
		if s.of[e.key] == e.stamp {
			keys = append(keys, e.key)
		}
	}
	return keys, s.last
}

// Now returns the newest stamp.
func (s *Set[K]) Now() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}
