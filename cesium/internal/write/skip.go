// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/invariants"
)

// skips holds the skip predicate of the running Write, Commit, or EndDomain of a Writer
// for all of its groups. A nil *skips skips nothing.
type skips struct {
	// guard catches a predicate that calls into Cesium.
	guard *SkipGuard
	// ask is the predicate of the caller, or nil when it gave none.
	ask func(channel.Key) bool
	// answers holds the answers of ask for the keys of adaptive groups while kept is
	// true, so that a Write asks once for each. The other groups ask at each use, since
	// a Write can wait, and a key can lose control meanwhile.
	answers map[channel.Key]bool
	kept    bool
}

// begin sets the predicate of a call. A Write keeps the answers for adaptive groups.
func (s *skips) begin(ask func(channel.Key) bool, keep bool) {
	s.ask, s.kept = ask, keep
	clear(s.answers)
}

// call calls ask, with the goroutine marked in a test build.
func (s *skips) call(k channel.Key) bool {
	if !invariants.Enabled {
		return s.ask(k)
	}
	id := s.guard.enter()
	defer s.guard.leave(id)
	return s.ask(k)
}

// asked reports whether ask skips k, a key of w. For the clock of a group that a move
// made, it asks for the clock of the declared group.
func (s *skips) asked(w *logWriter, k channel.Key) bool {
	if s == nil || s.ask == nil {
		return false
	}
	if k == w.clock && w.moved() {
		k = w.adapt.declared
	}
	if w.adapt == nil || !s.kept {
		return s.call(k)
	}
	skipped, ok := s.answers[k]
	if !ok {
		skipped = s.call(k)
		s.answers[k] = skipped
	}
	return skipped
}

// holds reports whether w leaves out k, one of its keys: another writer claims k, or
// ask skips it.
func (s *skips) holds(w *logWriter, k channel.Key) bool {
	if s == nil {
		return false
	}
	if lk, ok := w.byKey[k]; ok && lk.unclaimed != nil {
		return true
	}
	return s.asked(w, k)
}
