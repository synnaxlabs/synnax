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
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/x/telem"
)

// Snapshot is the version of a Domain index around a time range at one count of
// deletes. Its lookups give the stamps of that version after a later delete changed the
// index. A Snapshot is not safe for concurrent use, and must not be copied once in use.
type Snapshot struct {
	idx  Domain
	snap domain.Snapshot
}

// Deletes returns the count of deletes that changed the index, or zero when its DB is
// not a *domain.DB, as no other layout deletes under a read.
func (i *Domain) Deletes() uint64 {
	if db, ok := i.DB.(*domain.DB); ok {
		return db.Deletes()
	}
	return 0
}

// Snapshot sets s to the version of the index around tr: the domains that overlap tr,
// with the domain before them and the domain after them. It reuses the memory of s. It
// returns false, and leaves s as it was, when the DB of the index is not a *domain.DB.
func (i *Domain) Snapshot(s *Snapshot, tr telem.TimeRange) bool {
	db, ok := i.DB.(*domain.DB)
	if !ok {
		return false
	}
	db.Snapshot(&s.snap, tr)
	s.idx.Instrumentation, s.idx.Channel, s.idx.DB = i.Instrumentation, i.Channel, &s.snap
	return true
}

// Deletes returns the count of deletes of the index at the snapshot.
func (s *Snapshot) Deletes() uint64 { return s.snap.Deletes() }

// Domain returns the index as it was at the snapshot.
func (s *Snapshot) Domain() *Domain { return &s.idx }
