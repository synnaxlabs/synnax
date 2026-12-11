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
// removed or cut, at their positions before the delete. A Version holds no lock, so it
// never delays a delete or a garbage collection. A reader of a domain whose bytes a
// garbage collection removed returns ErrDeletedDuringRead. A Version is safe for
// concurrent use.
type Version struct {
	db *DB
	// idx is the copy of the index before the delete. Nothing changes it.
	idx *index
	// deletes is the count of deletes of the DB before the delete.
	deletes uint64
}

var _ Source = (*Version)(nil)

// Deletes returns the count of deletes that changed the DB. A delete adds to it before
// it changes a domain, so a reader that finds the count unchanged after it read the
// domains read none that a delete changed since.
func (db *DB) Deletes() uint64 { return db.idx.deletes.Load() }

// Snapshot returns the count of deletes of the DB, as Deletes does, which names the
// domains as readers see them now. From the first Snapshot on, each delete keeps the
// domains as they were before it until the next garbage collection, so that Version
// finds them. The DB keeps at most one Version for each delete since the last garbage
// collection.
func (db *DB) Snapshot() uint64 {
	if !db.idx.snapshotted.Load() {
		db.idx.mu.Lock()
		db.idx.snapshotted.Store(true)
		db.idx.mu.Unlock()
	}
	return db.idx.deletes.Load()
}

// Version returns the domains of the DB as readers saw them at deletes, a count that
// Snapshot returned, once a delete changed them since. It returns ErrDeletedDuringRead
// when no delete changed them since, or when a garbage collection dropped them.
func (db *DB) Version(deletes uint64) (*Version, error) {
	db.idx.mu.RLock()
	defer db.idx.mu.RUnlock()
	// Each delete adds to the count, so the versions are in order of their counts.
	i, found := slices.BinarySearchFunc(
		db.idx.mu.versions,
		deletes,
		func(v *Version, deletes uint64) int { return cmp.Compare(v.deletes, deletes) },
	)
	if !found {
		return nil, ErrDeletedDuringRead
	}
	return db.idx.mu.versions[i], nil
}

// OpenCursor implements Source.
func (v *Version) OpenCursor(cfg IteratorConfig) Cursor {
	v.db.resourceCount.Add(1)
	c := Cursor{it: Iterator{db: v.db, idx: v.idx}}
	c.it.SetBounds(cfg.Bounds)
	return c
}

// unprotectedKeepVersion keeps a Version of the index as readers see it now, once a
// reader took a Snapshot of the DB. The caller holds the lock of the index and has not
// changed it.
func (db *DB) unprotectedKeepVersion() {
	if !db.idx.snapshotted.Load() {
		return
	}
	idx := &index{Instrumentation: db.idx.Instrumentation}
	idx.mu.pointers = slices.Clone(db.idx.mu.pointers)
	idx.mu.staged = slices.Clone(db.idx.mu.staged)
	idx.mu.rewrites = maps.Clone(db.idx.mu.rewrites)
	db.idx.mu.versions = append(
		db.idx.mu.versions,
		&Version{db: db, idx: idx, deletes: db.idx.deletes.Load()},
	)
}

// dropVersions drops each Version that the DB keeps.
func (db *DB) dropVersions() {
	if !db.idx.snapshotted.Load() {
		return
	}
	db.idx.mu.Lock()
	db.idx.mu.versions = nil
	db.idx.mu.Unlock()
}
