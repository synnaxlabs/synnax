// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index

import "github.com/synnaxlabs/cesium/internal/domain"

// Deletes returns the count of deletes that changed the index, or zero when its DB is
// not a *domain.DB, as no other layout deletes under a read.
func (i *Domain) Deletes() uint64 {
	if db, ok := i.DB.(*domain.DB); ok {
		return db.Deletes()
	}
	return 0
}

// Snapshot returns the count of deletes of the index, which names the index as lookups
// see it now, and holds it for the caller, as domain.DB.Snapshot does with prev and
// held. While the caller holds the count, a delete keeps the index as it was before it,
// so that Version finds it. ok is false, and the caller holds nothing, when the DB of
// the index is not a *domain.DB, as no other layout deletes under a read.
func (i *Domain) Snapshot(prev uint64, held bool) (deletes uint64, ok bool) {
	db, ok := i.DB.(*domain.DB)
	if !ok {
		return 0, false
	}
	return db.Snapshot(prev, held), true
}

// ReleaseSnapshot releases a count of deletes that Snapshot returned with ok true. It
// panics when the caller does not hold deletes.
func (i *Domain) ReleaseSnapshot(deletes uint64) {
	db, ok := i.DB.(*domain.DB)
	if !ok {
		panic("index: ReleaseSnapshot of an index that no reader holds")
	}
	db.ReleaseSnapshot(deletes)
}

// Version returns the index as it was at deletes, a count that the caller holds from
// Snapshot, once a delete changed it since. It returns domain.ErrDeletedDuringRead when
// no delete changed it since, or when the caller does not hold deletes.
func (i *Domain) Version(deletes uint64) (*Domain, error) {
	db, ok := i.DB.(*domain.DB)
	if !ok {
		return nil, domain.ErrDeletedDuringRead
	}
	v, err := db.Version(deletes)
	if err != nil {
		return nil, err
	}
	return &Domain{Instrumentation: i.Instrumentation, Channel: i.Channel, DB: v}, nil
}
