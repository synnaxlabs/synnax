// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
)

// unitAdopter is the service of a record that holds numbers which a new unit of a
// channel would change.
type unitAdopter interface {
	// AdoptUnits changes each record that uses a channel of labels so that its numbers
	// stay the same under the new unit. It leaves the holders that keep accepts, and
	// nil keep accepts none.
	AdoptUnits(
		ctx context.Context,
		tx gorp.Tx,
		labels map[channel.Key]channel.UnitLabel,
		keep func(holder gorp.Target) bool,
	) error
	// KeepUnits gives each record that uses the channel with key, and that names no
	// unit for it, the one that move leaves, so its numbers mean what they did.
	KeepUnits(
		ctx context.Context,
		tx gorp.Tx,
		key channel.Key,
		move channel.UnitMove,
	) error
}

// keepUnits runs KeepUnits of each of adopters.
func keepUnits(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	move channel.UnitMove,
	adopters ...unitAdopter,
) error {
	for _, a := range adopters {
		if err := a.KeepUnits(ctx, tx, key, move); err != nil {
			return err
		}
	}
	return nil
}

// adoptUnits runs AdoptUnits of each of adopters.
func adoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
	adopters ...unitAdopter,
) error {
	if len(labels) == 0 {
		return nil
	}
	for _, a := range adopters {
		if err := a.AdoptUnits(ctx, tx, labels, keep); err != nil {
			return err
		}
	}
	return nil
}

// newArcListMigration returns the migration that stores the channels of each Arc.
// AdoptUnits finds an Arc by them, and a Driver can give a channel its first unit as
// soon as the Core opens. The migration runs after each one that changes a stored Arc.
func newArcListMigration(arcs *arc.Service) gorp.Migration {
	return migrate.New(
		"v63_list_arc_channels",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			return arcs.StoreLists(ctx, tx)
		},
	)
}

// newUnitMigration returns the migration that keeps the numbers of adopters as they
// were for each channel that got its unit before a typed unit converted the number.
func newUnitMigration(
	channels *channel.Service,
	adopters ...unitAdopter,
) gorp.Migration {
	return migrate.New(
		"v63_adopt_channel_units",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			units, err := channels.AllUnitTexts(ctx, tx)
			if err != nil {
				return err
			}
			return adoptUnits(ctx, tx, vis.FirstLabels(units), nil, adopters...)
		},
	)
}
