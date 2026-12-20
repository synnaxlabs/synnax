// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h what a task reads from the slave with key: its identity, its PDO
// entries, and the calibrations in its catalog, read through snap. An edit to one of
// them changes the hash, and any other edit, such as a rename or a new value of a
// setting, does not. It returns the slave. When no slave has key, it writes only that
// the slave is absent and returns the zero Slave.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key Key,
) (Slave, error) {
	var found Slave
	_, err := s.table.HashEntry(ctx, snap, h, &key, func(sl *Slave) {
		found = *sl
		*sl = Slave{
			Serial:      sl.Serial,
			VendorID:    sl.VendorID,
			ProductCode: sl.ProductCode,
			Revision:    sl.Revision,
			PDOs:        sl.PDOs,
			Settings:    calibrations(sl.Settings),
		}
	})
	if err != nil {
		return Slave{}, err
	}
	return found, nil
}

// calibrations returns settings with only the entries that hold a calibration, or nil
// when there are none.
func calibrations(settings *Settings) *Settings {
	if settings == nil {
		return nil
	}
	var entries []CatalogEntry
	for _, input := range settings.Channels {
		for _, e := range input.Entries {
			if e.Calibration != nil {
				entries = append(
					entries,
					CatalogEntry{Address: e.Address, Calibration: e.Calibration},
				)
			}
		}
	}
	if len(entries) == 0 {
		return nil
	}
	return &Settings{Channels: []CatalogInput{{Entries: entries}}}
}
