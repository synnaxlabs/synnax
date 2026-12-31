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
	// OfHandle is true when Place holds the handle of Record in place of its name.
	OfHandle bool
}

// compared returns the place of a in the form that the index of its kind compares.
func (a Arrival) compared() Sibling {
	if a.OfHandle {
		return a.Place.FoldHandle()
	}
	return a.Place
}

// ArrivalsOf returns the arrivals of each of groups at its name and at its handle under
// its parent, which hold their values after the change. It leaves out a group whose
// parent is no group, project, or rack, as it has no place among siblings.
func ArrivalsOf(groups ...Group) []Arrival {
	arrivals := make([]Arrival, 0, 2*len(groups))
	for _, g := range groups {
		place, ok := siblingOf(g)
		if !ok {
			continue
		}
		a := Arrival{
			Record: gorp.NewTarget(tableName, g.Key),
			Scope:  g.Scope,
			Place:  place,
		}
		arrivals = append(arrivals, a)
		if g.Handle != "" {
			a.Place.Name, a.OfHandle = g.Handle, true
			arrivals = append(arrivals, a)
		}
	}
	return arrivals
}

// CheckArrivals returns the gorp.UniqueError that a write of arrivals, in order,
// returns for the first place that another record or group refuses, as seen by snap, or
// that two of them clash over. SiblingError makes it a validation error. It passes over
// the holders in gone, which the change deletes, and those that allowed refuses, so
// that its answer names no record that the caller cannot see. A nil allowed accepts
// each record. A scope that holds no record type holds no places.
func (s *Service) CheckArrivals(
	ctx context.Context,
	snap gorp.Snapshot,
	arrivals []Arrival,
	gone set.Set[gorp.Target],
	allowed func(resource.ID) (bool, error),
) error {
	// arrived holds the arrivals passed so far by scope and place without its project,
	// so each clash is among the arrivals of one entry.
	type spot struct {
		scope    resource.Type
		place    Sibling
		ofHandle bool
	}
	arrived := make(map[spot][]Arrival, len(arrivals))
	for _, a := range arrivals {
		index, space := s.siblings[a.Scope], siblingSpace(a.Scope)
		if a.OfHandle {
			index, space = s.handles[a.Scope], handleSpacePrefix+handleSpace(a.Scope)
		}
		if index == nil {
			continue
		}
		place := a.compared()
		unowned, _ := place.Unowned()
		at := spot{scope: a.Scope, place: unowned, ofHandle: a.OfHandle}
		var clashes []gorp.UniqueError
		for _, other := range arrived[at] {
			to := other.compared()
			if to == place || to == unowned || place == unowned {
				clashes = append(clashes, gorp.UniqueError{
					Space:  space,
					Holder: other.Record,
					Value:  a.Place,
					Held:   other.Place,
				})
			}
		}
		arrived[at] = append(arrived[at], a)
		stored, err := index.Clashes(ctx, snap, a.Place)
		if err != nil {
			return err
		}
		for _, clash := range append(clashes, stored...) {
			if clash.Holder == a.Record || gone.Contains(clash.Holder) {
				continue
			}
			if allowed != nil {
				id := resource.ID{
					Type: resource.Type(clash.Holder.Table), Key: clash.Holder.Key,
				}
				if ok, err := allowed(id); err != nil {
					return err
				} else if !ok {
					continue
				}
			}
			return clash
		}
	}
	return nil
}
