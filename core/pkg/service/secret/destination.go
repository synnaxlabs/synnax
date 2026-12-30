// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
)

// Destination declares, for the records of one table that uses secrets, which changes
// send those secrets to another place or in another way.
type Destination struct {
	table string
	// ofUsers is true when a change redirects the records that use the changed record.
	ofUsers bool
	changed func(
		ctx context.Context,
		before, after gorp.Snapshot,
		record resource.ID,
	) (bool, error)
}

// NewDestination returns the Destination of the records of type t, which table stores.
// strip clears each field that does not decide where a record sends its secrets or how
// it protects them, such as its name. A change to any other field changes the
// destination, so a new field counts until strip clears it.
func NewDestination[K gorp.Key, E gorp.Entry[K]](
	t resource.Type,
	table *gorp.Table[K, E],
	parseKey func(resource.ID) (K, error),
	strip func(E),
) Destination {
	return Destination{
		table: string(t),
		changed: func(
			ctx context.Context,
			before, after gorp.Snapshot,
			record resource.ID,
		) (bool, error) {
			key, err := parseKey(record)
			if err != nil {
				return false, err
			}
			sum := func(snap gorp.Snapshot) (string, error) {
				h := content.NewHash()
				_, err := table.HashEntry(ctx, snap, &h, &key, strip)
				return h.Sum(), err
			}
			old, err := sum(before)
			if err != nil {
				return false, err
			}
			updated, err := sum(after)
			return old != updated, err
		},
	}
}

// NoDestination returns the Destination of a table whose records use secrets and hold
// no field that decides where the secrets go.
func NoDestination(table string) Destination { return Destination{table: table} }

// OfUsers returns a copy of d whose changes redirect the secrets of each record that
// uses the changed record, in place of its own. Use it for a record that others trust,
// such as a certificate.
func (d Destination) OfUsers() Destination {
	d.ofUsers = true
	return d
}

// Redirects returns a function that returns the records whose secrets go to another
// place, or in another way, because of what tx changed in record. It compares tx with
// the committed record in db. It returns none for a table with no destination.
// Redirects returns an error when a table of db holds secrets and destinations does not
// declare it. Call it after every table that uses secrets opens.
func Redirects(
	db *gorp.DB,
	destinations ...Destination,
) (func(context.Context, gorp.Tx, gorp.Target) ([]gorp.Target, error), error) {
	for _, ref := range db.References(tableName) {
		if !slices.ContainsFunc(destinations, func(d Destination) bool {
			return d.table == ref.ID.Table
		}) {
			return nil, errors.Newf(
				"[secret] - table %s uses secrets and declares no destination",
				ref.ID.Table,
			)
		}
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		record gorp.Target,
	) ([]gorp.Target, error) {
		i := slices.IndexFunc(destinations, func(d Destination) bool {
			return d.table == record.Table
		})
		if i < 0 || destinations[i].changed == nil {
			return nil, nil
		}
		d := destinations[i]
		changed, err := d.changed(ctx, db, tx, resource.ID{
			Type: resource.Type(record.Table),
			Key:  record.Key,
		})
		if err != nil || !changed {
			return nil, err
		}
		if d.ofUsers {
			return db.Uses(ctx, tx, record)
		}
		return []gorp.Target{record}, nil
	}, nil
}
