// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// Arrival is a record or a group that a planned change puts at a place.
type Arrival struct {
	// Record is the record or the group.
	Record gorp.Target
	// Scope is the scope of the group, or the scope that the record is a member of.
	Scope resource.Type
	// Place is where the change puts Record.
	Place Sibling
}

// ArrivalsOf returns the arrival of each of groups at its name and parent, which hold
// their values after the change. It leaves out a group whose parent is not a group, as
// it has no place among siblings.
func ArrivalsOf(groups ...Group) []Arrival {
	arrivals := make([]Arrival, 0, len(groups))
	for _, g := range groups {
		if place, ok := siblingOf(g); ok {
			arrivals = append(arrivals, Arrival{
				Record: gorp.NewTarget(tableName, g.Key),
				Scope:  g.Scope,
				Place:  place,
			})
		}
	}
	return arrivals
}

// CheckArrivals returns the gorp.UniqueError that a write of arrivals, in order,
// returns for the first place that another record or group holds, as seen by snap, or
// that two of them share. SiblingError makes it a validation error. It passes over the
// holders in gone, which the change deletes, and those that allowed refuses, so that
// its answer names no record that the caller cannot see. A nil allowed accepts each
// record. A scope that is not namespaced holds no places.
func (s *Service) CheckArrivals(
	ctx context.Context,
	snap gorp.Snapshot,
	arrivals []Arrival,
	gone set.Set[gorp.Target],
	allowed func(resource.ID) (bool, error),
) error {
	type spot struct {
		scope resource.Type
		place Sibling
	}
	arrived := make(map[spot]gorp.Target, len(arrivals))
	for _, a := range arrivals {
		index, ok := s.siblings[a.Scope]
		if !ok {
			continue
		}
		at := spot{scope: a.Scope, place: a.Place}
		holder, found := arrived[at]
		if !found {
			arrived[at] = a.Record
			var err error
			if holder, found, err = index.Holder(ctx, snap, a.Place); err != nil {
				return err
			}
		}
		if !found || holder == a.Record || gone.Contains(holder) {
			continue
		}
		if allowed != nil {
			id := resource.ID{Type: resource.Type(holder.Table), Key: holder.Key}
			if ok, err := allowed(id); err != nil {
				return err
			} else if !ok {
				continue
			}
		}
		return gorp.UniqueError{
			Space:  SiblingSpace(a.Scope),
			Holder: holder,
			Value:  a.Place,
		}
	}
	return nil
}
