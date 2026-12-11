// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import "github.com/synnaxlabs/x/telem"

// Snapshot is a copy of the domains of a DB around a time range, as readers saw them at
// one count of deletes. A cursor of a Snapshot moves over the copy, so it still finds
// the domains that a later delete removed or cut, at their positions before the delete.
// A Snapshot holds no lock, so it never delays a delete or a garbage collection. A
// reader of a domain whose bytes a garbage collection removed returns
// ErrDeletedDuringRead. A Snapshot is not safe for concurrent use, and must not be
// copied once in use.
type Snapshot struct {
	db *DB
	// idx holds the copied domains, the staged commits, and the rewrite counts of their
	// files.
	idx index
	// base is the position in the index of db of the first copied domain.
	base    int
	deletes uint64
}

var _ Source = (*Snapshot)(nil)

// Deletes returns the count of deletes that changed the DB. A delete adds to it before
// it changes a domain, so a reader that finds the count unchanged after it read the
// domains read none that a delete changed since.
func (db *DB) Deletes() uint64 { return db.idx.deletes.Load() }

// Snapshot sets s to the domains of the DB that overlap tr, with the domain before them
// and the domain after them, at the count of deletes that s.Deletes then returns. It
// reuses the memory of s.
func (db *DB) Snapshot(s *Snapshot, tr telem.TimeRange) {
	s.db = db
	s.idx.Instrumentation = db.idx.Instrumentation
	if s.idx.mu.rewrites == nil {
		s.idx.mu.rewrites = make(map[uint16]uint64)
	}
	clear(s.idx.mu.rewrites)
	db.idx.read(func() {
		s.deletes = db.idx.deletes.Load()
		ptrs := db.idx.mu.pointers
		lo, exact := db.idx.unprotectedSearch(tr.Start.SpanRange(0))
		if exact {
			lo--
		}
		lo = max(lo, 0)
		hi, _ := db.idx.unprotectedSearch((tr.End - 1).SpanRange(0))
		hi = min(hi+1, len(ptrs)-1)
		s.base, s.idx.mu.pointers = lo, s.idx.mu.pointers[:0]
		if lo <= hi {
			s.idx.mu.pointers = append(s.idx.mu.pointers, ptrs[lo:hi+1]...)
		}
		s.idx.mu.staged = append(s.idx.mu.staged[:0], db.idx.mu.staged...)
		for _, p := range s.idx.mu.pointers {
			s.idx.mu.rewrites[p.fileKey] = db.idx.mu.rewrites[p.fileKey]
		}
	})
}

// Deletes returns the count of deletes of the DB at the snapshot.
func (s *Snapshot) Deletes() uint64 { return s.deletes }

// OpenCursor implements Source. The cursor moves over the copied domains.
func (s *Snapshot) OpenCursor(cfg IteratorConfig) Cursor {
	s.db.resourceCount.Add(1)
	c := Cursor{it: Iterator{db: s.db, idx: &s.idx, base: s.base}}
	c.it.SetBounds(cfg.Bounds)
	return c
}
