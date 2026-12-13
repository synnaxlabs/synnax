// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import (
	"cmp"
	"maps"
	"slices"
)

// Version is the domains of a DB as readers saw them before a delete. A cursor of a
// Version moves over those domains, so it still finds the domains that the delete
// removed or cut, at their positions before the delete, and the domains that a garbage
// collection moved since. A Version holds no lock, so it never delays a delete or a
// garbage collection. A reader of a domain whose bytes a garbage collection removed
// returns ErrDeletedDuringRead. A Version is safe for concurrent use.
type Version struct {
	db *DB
	// idx is the copy of the index before the delete. Nothing changes it.
	idx *index
}

var _ Source = (*Version)(nil)

// Deletes returns the count of deletes that changed the DB. A delete adds to it before
// it changes a domain, so a reader that finds the count unchanged after it read the
// domains read none that a delete changed since.
func (db *DB) Deletes() uint64 { return db.idx.deletes.Load() }

// snapshot is a count of deletes that readers hold.
type snapshot struct {
	deletes uint64
	// readers is the count of readers that hold deletes.
	readers int
	// version is the index at deletes, kept by the delete after it, or nil while no
	// delete changed the index since.
	version *Version
}

// Snapshot returns the count of deletes of the DB, as Deletes does, which names the
// domains as readers see them now, and holds that count for the caller. A delete keeps
// the domains as they were before it, so that Version finds them, only while a caller
// holds the count before it, and the DB drops them once no caller holds that count. So
// the DB keeps at most one Version for each count that callers hold. held is true when
// the caller holds prev from an earlier Snapshot, which this call releases when the
// count changed since. The caller releases the count that it holds with
// ReleaseSnapshot.
func (db *DB) Snapshot(prev uint64, held bool) uint64 {
	if held && db.idx.deletes.Load() == prev {
		return prev
	}
	db.idx.holds.Lock()
	defer db.idx.holds.Unlock()
	deletes := db.idx.deletes.Load()
	if held {
		if deletes == prev {
			return prev
		}
		db.unprotectedRelease(prev)
	}
	if n := len(db.idx.snapshots); n > 0 && db.idx.snapshots[n-1].deletes == deletes {
		db.idx.snapshots[n-1].readers++
	} else {
		db.idx.snapshots = append(
			db.idx.snapshots,
			snapshot{deletes: deletes, readers: 1},
		)
	}
	return deletes
}

// ReleaseSnapshot releases a count of deletes that Snapshot returned to the caller. It
// panics when the caller does not hold deletes.
func (db *DB) ReleaseSnapshot(deletes uint64) {
	db.idx.holds.Lock()
	defer db.idx.holds.Unlock()
	db.unprotectedRelease(deletes)
}

// Version returns the domains of the DB as readers saw them at deletes, a count that
// the caller holds from Snapshot, once a delete changed them since. It returns
// ErrDeletedDuringRead when no delete changed them since, or when no caller holds
// deletes.
func (db *DB) Version(deletes uint64) (*Version, error) {
	db.idx.holds.Lock()
	defer db.idx.holds.Unlock()
	i, found := db.unprotectedFindSnapshot(deletes)
	if !found || db.idx.snapshots[i].version == nil {
		return nil, ErrDeletedDuringRead
	}
	return db.idx.snapshots[i].version, nil
}

// OpenCursor implements Source.
func (v *Version) OpenCursor(cfg IteratorConfig) Cursor {
	v.db.resourceCount.Add(1)
	c := Cursor{it: Iterator{db: v.db, idx: v.idx}}
	c.it.SetBounds(cfg.Bounds)
	return c
}

// unprotectedCountDelete adds a delete to the count of deletes. When a reader holds the
// count before it, it first keeps a Version of the index as readers see it now. The
// caller holds the lock of the index and has not changed it.
func (db *DB) unprotectedCountDelete() {
	db.idx.holds.Lock()
	defer db.idx.holds.Unlock()
	deletes := db.idx.deletes.Load()
	if n := len(db.idx.snapshots); n > 0 && db.idx.snapshots[n-1].deletes == deletes {
		idx := &index{Instrumentation: db.idx.Instrumentation}
		idx.mu.pointers = slices.Clone(db.idx.mu.pointers)
		idx.mu.staged = slices.Clone(db.idx.mu.staged)
		// The index changes the commits of a staged domain in place.
		for i := range idx.mu.staged {
			idx.mu.staged[i].commits = slices.Clone(idx.mu.staged[i].commits)
		}
		idx.mu.rewrites = maps.Clone(db.idx.mu.rewrites)
		db.idx.snapshots[n-1].version = &Version{db: db, idx: idx}
	}
	db.idx.deletes.Add(1)
}

// unprotectedRelease releases a count of deletes that a reader holds, and drops it with
// its Version once no reader holds it. The caller holds the holds lock.
func (db *DB) unprotectedRelease(deletes uint64) {
	i, found := db.unprotectedFindSnapshot(deletes)
	if !found {
		panic("domain: ReleaseSnapshot of a count of deletes that no reader holds")
	}
	if db.idx.snapshots[i].readers--; db.idx.snapshots[i].readers == 0 {
		db.idx.snapshots = slices.Delete(db.idx.snapshots, i, i+1)
	}
}

// unprotectedFindSnapshot returns the position of deletes in the snapshots, and true
// when a reader holds it. The caller holds the holds lock.
func (db *DB) unprotectedFindSnapshot(deletes uint64) (int, bool) {
	return slices.BinarySearchFunc(
		db.idx.snapshots,
		deletes,
		func(s snapshot, deletes uint64) int { return cmp.Compare(s.deletes, deletes) },
	)
}
