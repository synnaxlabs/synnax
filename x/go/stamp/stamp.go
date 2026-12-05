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

import "sync"

// Set gives each key a new stamp when it changes, so a reader can ask which keys
// changed after a stamp that it saw. It is safe for concurrent use.
type Set[K comparable] struct {
	mu   sync.Mutex
	last uint64
	of   map[K]uint64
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
		s.of[k] = s.last
	}
}

// Since returns the keys whose stamp is newer than since, in no order, and the newest
// stamp.
func (s *Set[K]) Since(since uint64) ([]K, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []K
	for k, v := range s.of {
		if v > since {
			keys = append(keys, k)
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
